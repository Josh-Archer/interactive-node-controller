package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestParseOptionsDefaults(t *testing.T) {
	o, err := parseOptions(nil, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if o.eviction.Enabled || !o.eviction.Audit || !o.policy.FailClosed || !o.leaderElect || o.showVersion {
		t.Fatalf("unexpected safety defaults: %+v", o)
	}
	if o.enrollmentNamespace != "interactive-node-controller" || o.metricsAddress != ":8080" || o.probeAddress != ":8081" {
		t.Fatalf("unexpected address defaults: %+v", o)
	}
	if o.policy.StaleAfter != time.Minute || o.eviction.MaxPerReconcile != 1 {
		t.Fatalf("unexpected numeric defaults: %+v", o)
	}
	for _, ns := range []string{"kube-system", "kube-public", "kube-node-lease"} {
		if _, ok := o.eviction.ProtectedNamespaces[ns]; !ok {
			t.Fatalf("namespace %s not protected by default", ns)
		}
	}
	if err := o.policy.Validate(); err != nil {
		t.Fatalf("default taint policy invalid: %v", err)
	}
	if err := o.eviction.Validate(); err != nil {
		t.Fatalf("default eviction policy invalid: %v", err)
	}
}

func TestParseOptionsOverrides(t *testing.T) {
	o, err := parseOptions([]string{
		"--eviction-enabled=true", "--eviction-audit=false", "--fail-closed=false",
		"--stale-after", "90s", "--eviction-max-per-reconcile=3",
		"--eviction-protected-namespaces= a , ,b ", "--leader-elect=false",
		"--enrollment-namespace=ns1", "--burst-taint-key=burst/key", "--version",
		"--eviction-standard-per-node=2", "--eviction-lossy-global=7",
	}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if !o.eviction.Enabled || o.eviction.Audit || o.policy.FailClosed || o.leaderElect || !o.showVersion {
		t.Fatalf("bool overrides not applied: %+v", o)
	}
	if o.policy.StaleAfter != 90*time.Second || o.eviction.MaxPerReconcile != 3 || o.enrollmentNamespace != "ns1" || o.policy.BurstTaintKey != "burst/key" {
		t.Fatalf("overrides not applied: %+v", o)
	}
	if o.eviction.StandardBudget.PerNode != 2 || o.eviction.LossyBudget.Global != 7 {
		t.Fatalf("budget overrides not applied: %+v", o.eviction)
	}
	if len(o.eviction.ProtectedNamespaces) != 2 {
		t.Fatalf("protected namespaces = %v", o.eviction.ProtectedNamespaces)
	}
}

func TestParseOptionsRejectsStrayArguments(t *testing.T) {
	for name, args := range map[string][]string{
		"space separated bool": {"--eviction-enabled", "false"},
		"later flags not lost": {"--eviction-enabled", "false", "--stale-after=5s"},
		"bare word":            {"run"},
		"after double dash":    {"--", "--eviction-enabled"},
		"trailing positional":  {"--fail-closed=false", "extra"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseOptions(args, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), "unexpected argument") {
				t.Fatalf("err = %v, want unexpected argument", err)
			}
		})
	}
}

func TestParseOptionsRejectsBadFlags(t *testing.T) {
	for name, args := range map[string][]string{
		"unknown flag": {"--nope"},
		"bad duration": {"--stale-after=soon"},
		"bad int":      {"--eviction-max-per-reconcile=many"},
		"bad bool":     {"--leader-elect=maybe"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseOptions(args, &bytes.Buffer{}); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestParseOptionsPolicyValidation(t *testing.T) {
	o, err := parseOptions([]string{"--stale-after=0s", "--eviction-evictable-label=a b"}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if o.policy.Validate() == nil {
		t.Fatal("zero stale-after should fail taint policy validation")
	}
	if o.eviction.Validate() == nil {
		t.Fatal("whitespace evictable label should fail eviction validation")
	}
}

func TestParseOptionsHelpWritesUsage(t *testing.T) {
	var out bytes.Buffer
	if _, err := parseOptions([]string{"-h"}, &out); err == nil {
		t.Fatal("expected flag.ErrHelp")
	}
	if !strings.Contains(out.String(), "--eviction-enabled") && !strings.Contains(out.String(), "-eviction-enabled") {
		t.Fatalf("usage missing flags: %s", out.String())
	}
}

func TestParseNamespaces(t *testing.T) {
	got := parseNamespaces(" a,, b ,a,")
	if len(got) != 2 {
		t.Fatalf("got %v", got)
	}
	if len(parseNamespaces("")) != 0 {
		t.Fatal("empty input should yield no namespaces")
	}
}
