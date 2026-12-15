package controller

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	availabilityv1alpha1 "github.com/Josh-Archer/interactive-node-controller/api/v1alpha1"
	"github.com/Josh-Archer/interactive-node-controller/internal/config"
	"github.com/Josh-Archer/interactive-node-controller/internal/engine"
	"github.com/Josh-Archer/interactive-node-controller/internal/reporter"
	"github.com/Josh-Archer/interactive-node-controller/internal/signals"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// TestReporterReasonLimitEnvtest drives the real host-reporter Kubernetes
// client against an isolated API server with the installed CRD. A provider
// reason far over status.reason's maxLength must still land as a heartbeat
// (#126); the raw unbounded reason is rejected by the schema.
func TestReporterReasonLimitEnvtest(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("set KUBEBUILDER_ASSETS to run isolated API-server tests")
	}
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte("reporter-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tokenAuth := filepath.Join(dir, "token-auth.csv")
	if err := os.WriteFile(tokenAuth, []byte(`reporter-token,reporter,reporter-uid,"system:masters"`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	environment := &envtest.Environment{CRDDirectoryPaths: []string{"../../config/crd/bases"}, ErrorIfCRDPathMissing: true}
	environment.ControlPlane.GetAPIServer().Configure().Append("token-auth-file", tokenAuth)
	restConfig, err := environment.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := environment.Stop(); err != nil {
			t.Error(err)
		}
	})
	caFile := filepath.Join(dir, "ca.crt")
	if err := os.WriteFile(caFile, restConfig.CAData, 0o600); err != nil {
		t.Fatal(err)
	}
	scheme := runtime.NewScheme()
	if err := availabilityv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	direct, err := client.New(restConfig, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	activity := &availabilityv1alpha1.NodeActivity{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "reason-limit"},
		Spec:       availabilityv1alpha1.NodeActivitySpec{NodeName: "desktop"},
	}
	if err := direct.Create(ctx, activity); err != nil {
		t.Fatal(err)
	}
	host := strings.TrimSuffix(restConfig.Host, "/")
	if !strings.HasPrefix(host, "https://") {
		host = "https://" + host
	}
	destination, err := reporter.NewKubernetes(config.KubernetesConfig{
		APIServer: host, Namespace: "default", Name: "reason-limit",
		TokenFile: tokenFile, CAFile: caFile, Timeout: config.Duration{Duration: 10 * time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}

	long := "invalid NVIDIA utilization \"GPU-FAULT " + strings.Repeat("x", 3000) + "\""
	evaluator := engine.New(time.Minute, engine.DebounceSamples{Game: 1, Interactive: 1, Idle: 1})
	now := time.Now().UTC().Truncate(time.Second)
	status := evaluator.Next([]signals.Observation{{Provider: "nvidia", Activity: signals.ActivityUnknown, Reason: long}}, now)

	raw := status
	raw.Reason = "nvidia: " + long
	if err := destination.Report(ctx, raw); err == nil || !strings.Contains(err.Error(), "422") {
		t.Fatalf("unbounded reason report error = %v, want 422 from the CRD maxLength", err)
	}
	if err := destination.Report(ctx, status); err != nil {
		t.Fatalf("bounded reason heartbeat was rejected: %v", err)
	}
	stored := &availabilityv1alpha1.NodeActivity{}
	if err := direct.Get(ctx, client.ObjectKeyFromObject(activity), stored); err != nil {
		t.Fatal(err)
	}
	if stored.Status.State != availabilityv1alpha1.StateUnknown || !stored.Status.FailClosed || !stored.Status.HeartbeatAt.Equal(now) {
		t.Fatalf("stored status = %#v, want the unknown fail-closed heartbeat", stored.Status)
	}
	if len(stored.Status.Reason) > availabilityv1alpha1.MaxStatusReasonLength || !strings.HasPrefix(stored.Status.Reason, "nvidia: invalid NVIDIA utilization") {
		t.Fatalf("stored reason has %d bytes: %.60q", len(stored.Status.Reason), stored.Status.Reason)
	}
}
