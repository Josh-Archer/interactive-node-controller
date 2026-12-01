package main

import (
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	availabilityv1alpha1 "github.com/Josh-Archer/interactive-node-controller/api/v1alpha1"
	"github.com/Josh-Archer/interactive-node-controller/internal/controller"
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "interactive-node-controller:", err)
		os.Exit(1)
	}
}

func run() error {
	ctrl.SetLogger(logr.FromSlogHandler(slog.NewJSONHandler(os.Stderr, nil)))
	var policy controller.TaintPolicy
	var eviction controller.EvictionPolicy
	var metricsAddress, probeAddress string
	var enrollmentNamespace, protectedNamespaces string
	var leaderElect, showVersion bool
	flag.StringVar(&enrollmentNamespace, "enrollment-namespace", "interactive-node-controller", "trusted namespace for NodeActivity enrollments")
	flag.StringVar(&policy.Key, "taint-key", "availability.interactive-node.io/state", "taint key exclusively managed by this controller")
	flag.StringVar(&policy.InteractiveValue, "interactive-taint-value", "interactive", "taint value used for an interactive desktop")
	flag.StringVar(&policy.ActiveValue, "active-taint-value", "active", "taint value used for an active game")
	flag.StringVar(&policy.FailClosedValue, "fail-closed-taint-value", "unavailable", "taint value used for stale or unknown state")
	flag.StringVar(&policy.BurstTaintKey, "burst-taint-key", "", "optional secondary taint key applied with NoSchedule when node is not fresh idle")
	flag.DurationVar(&policy.StaleAfter, "stale-after", time.Minute, "heartbeat age after which the node fails closed")
	flag.DurationVar(&policy.HeartbeatSkew, "heartbeat-skew", controller.DefaultHeartbeatSkew, "future heartbeat lead still treated as fresh; 0 selects the default ("+controller.DefaultHeartbeatSkew.String()+"); a larger lead fails closed and does not authorize eviction")
	flag.BoolVar(&policy.FailClosed, "fail-closed", true, "apply NoSchedule for unknown or stale host state")
	flag.BoolVar(&eviction.Enabled, "eviction-enabled", false, "allow eligible Pods to be sent to the Kubernetes Eviction API")
	flag.BoolVar(&eviction.Audit, "eviction-audit", true, "audit eligible eviction candidates without calling the Eviction API")
	flag.StringVar(&protectedNamespaces, "eviction-protected-namespaces", "kube-system,kube-public,kube-node-lease", "comma-separated namespaces excluded from eviction")
	flag.IntVar(&eviction.MaxPerReconcile, "eviction-max-per-reconcile", 1, "default per-node eviction budget per interval for standard and lossy workloads when a class-specific per-node budget is unset; not reset every reconcile")
	flag.DurationVar(&eviction.BudgetInterval, "eviction-budget-interval", time.Minute, "default window that refills standard and lossy eviction budgets")
	flag.DurationVar(&eviction.RetryBackoff, "eviction-retry-backoff", 30*time.Second, "minimum delay before retrying a blocked eviction")
	flag.DurationVar(&eviction.RetryJitter, "eviction-retry-jitter", 5*time.Second, "maximum stable per-Pod-UID jitter added to a blocked eviction retry; capped at the retry backoff")
	flag.IntVar(&eviction.StandardBudget.PerNode, "eviction-standard-per-node", 0, "standard eviction API calls one node may make per budget interval; 0 inherits eviction-max-per-reconcile")
	flag.IntVar(&eviction.StandardBudget.Global, "eviction-standard-global", 0, "standard eviction API calls this process may make across all nodes per budget interval; 0 inherits the per-node budget")
	flag.DurationVar(&eviction.StandardBudget.Interval, "eviction-standard-interval", 0, "standard budget window; 0 inherits eviction-budget-interval")
	flag.IntVar(&eviction.StandardBudget.BurstPerNode, "eviction-standard-burst-per-node", 0, "maximum standard tokens stored for one node; 0 inherits the per-node budget")
	flag.IntVar(&eviction.StandardBudget.BurstGlobal, "eviction-standard-burst-global", 0, "maximum standard tokens stored for this process; 0 inherits the global budget")
	flag.IntVar(&eviction.LossyBudget.PerNode, "eviction-lossy-per-node", 0, "lossy eviction API calls one node may make per budget interval; 0 inherits eviction-max-per-reconcile")
	flag.IntVar(&eviction.LossyBudget.Global, "eviction-lossy-global", 0, "lossy eviction API calls this process may make across all nodes per budget interval; 0 inherits the lossy per-node budget")
	flag.DurationVar(&eviction.LossyBudget.Interval, "eviction-lossy-interval", 0, "lossy budget window; 0 inherits eviction-budget-interval")
	flag.IntVar(&eviction.LossyBudget.BurstPerNode, "eviction-lossy-burst-per-node", 0, "maximum lossy tokens stored for one node; 0 inherits the lossy per-node budget")
	flag.IntVar(&eviction.LossyBudget.BurstGlobal, "eviction-lossy-burst-global", 0, "maximum lossy tokens stored for this process; 0 inherits the lossy global budget")
	flag.StringVar(&eviction.EvictableLabel, "eviction-evictable-label", controller.EvictableLabel, "label whose exact value true opts a Pod into eviction")
	flag.StringVar(&metricsAddress, "metrics-bind-address", ":8080", "metrics bind address; use 0 to disable")
	flag.StringVar(&probeAddress, "health-probe-bind-address", ":8081", "health/readiness probe bind address")
	flag.BoolVar(&leaderElect, "leader-elect", true, "enable leader election")
	flag.BoolVar(&showVersion, "version", false, "print version and exit")
	flag.Parse()
	if showVersion {
		fmt.Println(version)
		return nil
	}
	if err := policy.Validate(); err != nil {
		return err
	}
	eviction.ProtectedNamespaces = parseNamespaces(protectedNamespaces)
	if err := eviction.Validate(); err != nil {
		return err
	}
	enrollmentCache, err := controller.EnrollmentCacheOptions(enrollmentNamespace)
	if err != nil {
		return err
	}
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return err
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		return err
	}
	if err := apiextensionsv1.AddToScheme(scheme); err != nil {
		return err
	}
	if err := availabilityv1alpha1.AddToScheme(scheme); err != nil {
		return err
	}
	manager, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                 scheme,
		Cache:                  enrollmentCache,
		Metrics:                metricsserver.Options{BindAddress: metricsAddress},
		HealthProbeBindAddress: probeAddress,
		LeaderElection:         leaderElect,
		LeaderElectionID:       "interactive-node-controller.availability.interactive-node.io",
	})
	if err != nil {
		return err
	}
	evictorClient, err := kubernetes.NewForConfig(manager.GetConfig())
	if err != nil {
		return err
	}
	reconciler := &controller.NodeActivityReconciler{Client: manager.GetClient(), Policy: policy, Eviction: eviction, Evictor: controller.KubernetesEvictionClient{Client: evictorClient}}
	if err := reconciler.SetupWithManager(manager); err != nil {
		return err
	}
	if err := manager.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return err
	}
	if err := manager.AddReadyzCheck("crd-schema", controller.NewCRDSchemaReadyzCheck(manager.GetAPIReader())); err != nil {
		return err
	}
	return manager.Start(ctrl.SetupSignalHandler())
}

func parseNamespaces(value string) map[string]struct{} {
	namespaces := make(map[string]struct{})
	for _, item := range strings.Split(value, ",") {
		if name := strings.TrimSpace(item); name != "" {
			namespaces[name] = struct{}{}
		}
	}
	return namespaces
}
