package reporter

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	v1alpha1 "github.com/Josh-Archer/interactive-node-controller/api/v1alpha1"
	"github.com/Josh-Archer/interactive-node-controller/internal/config"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

func TestKubernetesReporterPatchesOnlyBoundNodeActivityStatus(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("rotating-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var captured *http.Request
	var payload []byte
	client := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		captured = request.Clone(request.Context())
		payload, _ = io.ReadAll(request.Body)
		return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Body: io.NopCloser(strings.NewReader("{}")), Header: make(http.Header)}, nil
	})}
	cfg := config.KubernetesConfig{
		APIServer: "https://cluster.example:6443",
		Namespace: "interactive-node-controller",
		Name:      "workstation-1",
		TokenFile: tokenFile,
		CAFile:    "/unused/in/injected-client",
		Timeout:   config.Duration{Duration: time.Second},
	}
	reporter, err := NewKubernetesWithClient(cfg, client)
	if err != nil {
		t.Fatal(err)
	}
	status := Status{
		State: reporterStateActive(), Activity: v1alpha1.ActivityGame, Reason: "matched",
		ObservedAt: time.Unix(1, 0).UTC(), HeartbeatAt: time.Unix(2, 0).UTC(), Generation: 7, FailClosed: true,
	}
	if err := reporter.Report(context.Background(), status); err != nil {
		t.Fatal(err)
	}
	wantPath := "/apis/availability.interactive-node.io/v1alpha1/namespaces/interactive-node-controller/nodeactivities/workstation-1/status"
	if captured.Method != http.MethodPatch || captured.URL.Path != wantPath {
		t.Fatalf("request = %s %s, want PATCH %s", captured.Method, captured.URL.Path, wantPath)
	}
	if strings.Contains(captured.URL.Path, "/api/v1/nodes") || strings.Contains(string(payload), `"kind":"Node"`) {
		t.Fatalf("Node mutation invariant violated: %s %s", captured.URL.Path, payload)
	}
	if strings.Contains(string(payload), `"admission"`) {
		t.Fatalf("reporter patch must omit controller-owned admission: %s", payload)
	}
	if got := captured.Header.Get("Authorization"); got != "Bearer rotating-token" {
		t.Fatalf("Authorization = %q", got)
	}
	if got := captured.Header.Get("Content-Type"); got != "application/merge-patch+json" {
		t.Fatalf("Content-Type = %q", got)
	}
	var patch struct {
		Status Status `json:"status"`
	}
	if err := json.Unmarshal(payload, &patch); err != nil {
		t.Fatal(err)
	}
	if patch.Status.Generation != 7 || patch.Status.Reason != "matched" || !patch.Status.FailClosed {
		t.Fatalf("payload status = %#v", patch.Status)
	}
}

func TestKubernetesReporterReloadsTokenAndReportsErrors(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	var tokens []string
	client := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		tokens = append(tokens, request.Header.Get("Authorization"))
		return &http.Response{StatusCode: http.StatusForbidden, Status: "403 Forbidden", Body: io.NopCloser(strings.NewReader("denied")), Header: make(http.Header)}, nil
	})}
	cfg := config.KubernetesConfig{APIServer: "https://cluster.example", Namespace: "ns", Name: "host", TokenFile: tokenFile, CAFile: "/unused", Timeout: config.Duration{Duration: time.Second}}
	reporter, err := NewKubernetesWithClient(cfg, client)
	if err != nil {
		t.Fatal(err)
	}
	if err := reporter.Report(context.Background(), Status{}); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("Report() error = %v", err)
	}
	if err := os.WriteFile(tokenFile, []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = reporter.Report(context.Background(), Status{})
	if len(tokens) != 2 || tokens[0] != "Bearer first" || tokens[1] != "Bearer second" {
		t.Fatalf("tokens = %#v", tokens)
	}
}

func reporterStateActive() State { return StateActive }

func TestKubernetesReporterDoesNotFollowRedirects(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("secret-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var hits []string
	client := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		hits = append(hits, request.URL.String()+" auth="+request.Header.Get("Authorization"))
		h := make(http.Header)
		h.Set("Location", "http://cluster.example:6443/elsewhere")
		return &http.Response{StatusCode: http.StatusTemporaryRedirect, Status: "307 Temporary Redirect", Body: io.NopCloser(strings.NewReader("")), Header: h, Request: request}, nil
	})}
	cfg := config.KubernetesConfig{
		APIServer: "https://cluster.example:6443", Namespace: "interactive-node-controller", Name: "workstation-1",
		TokenFile: tokenFile, CAFile: "/unused/in/injected-client", Timeout: config.Duration{Duration: time.Second},
	}
	reporter, err := NewKubernetesWithClient(cfg, client)
	if err != nil {
		t.Fatal(err)
	}
	if client.CheckRedirect != nil {
		t.Fatal("caller's client was mutated")
	}
	err = reporter.Report(context.Background(), Status{State: reporterStateActive(), ObservedAt: time.Unix(1, 0).UTC(), HeartbeatAt: time.Unix(2, 0).UTC()})
	if err == nil || !strings.Contains(err.Error(), "307") {
		t.Fatalf("expected redirect to surface as error, got %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("redirect was followed: %v", hits)
	}
}

// A dotted NodeActivity name (DNS subdomain, e.g. an FQDN Node name) must map
// to exactly that object's status subresource and nothing else (#120).
func TestKubernetesReporterPatchesDottedNodeActivityName(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var rawPath, path string
	client := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		rawPath, path = request.URL.EscapedPath(), request.URL.Path
		return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Body: io.NopCloser(strings.NewReader("{}")), Header: make(http.Header)}, nil
	})}
	cfg := config.KubernetesConfig{
		APIServer: "https://cluster.example:6443", Namespace: "interactive-node-controller", Name: "desktop.lan",
		TokenFile: tokenFile, CAFile: "/unused", Timeout: config.Duration{Duration: time.Second},
	}
	reporter, err := NewKubernetesWithClient(cfg, client)
	if err != nil {
		t.Fatalf("NewKubernetesWithClient() = %v", err)
	}
	if err := reporter.Report(context.Background(), Status{State: reporterStateActive(), Activity: v1alpha1.ActivityGame, FailClosed: true}); err != nil {
		t.Fatal(err)
	}
	want := "/apis/availability.interactive-node.io/v1alpha1/namespaces/interactive-node-controller/nodeactivities/desktop.lan/status"
	if path != want || rawPath != want {
		t.Fatalf("path = %q (raw %q), want %q", path, rawPath, want)
	}
}
