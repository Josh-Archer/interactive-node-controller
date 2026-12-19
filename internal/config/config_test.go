package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestValidateSampleInterval(t *testing.T) {
	tests := []struct {
		name     string
		interval time.Duration
		wantErr  bool
	}{
		{name: "zero", interval: 0, wantErr: true},
		{name: "negative", interval: -time.Second, wantErr: true},
		{name: "positive", interval: time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Defaults()
			cfg.Agent.SampleInterval.Duration = tt.interval
			err := cfg.Validate()
			if tt.wantErr {
				if err == nil || err.Error() != "agent.sample_interval must be positive" {
					t.Fatalf("Validate() error = %v, want agent.sample_interval must be positive", err)
				}
			} else if err != nil {
				t.Fatalf("Validate() error = %v, want nil", err)
			}
		})
	}
}

func TestLoadDefaults(t *testing.T) {
	path := writeConfig(t, "{}\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.Agent.FailClosed || !cfg.Signals.Logind.Enabled || cfg.Signals.ActivityMode != "game" || cfg.Reporter.Mode != "stdout" {
		t.Fatalf("unsafe defaults: %#v", cfg)
	}
}

func TestLoadEmptyAndCommentOnlyKeepDefaults(t *testing.T) {
	for name, contents := range map[string]string{
		"empty":                "",
		"comment only":         "# all defaults\n",
		"document marker only": "---\n",
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := Load(writeConfig(t, contents))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if !reflect.DeepEqual(cfg, Defaults()) {
				t.Fatalf("Load() did not keep defaults: %#v", cfg)
			}
		})
	}
}

func TestLoadRejectsSecondYAMLDocument(t *testing.T) {
	_, err := Load(writeConfig(t, "agent:\n  fail_closed: true\n---\nreporter:\n  mode: kubernetes\n"))
	if err == nil || !strings.Contains(err.Error(), "multiple YAML documents") {
		t.Fatalf("Load() error = %v, want multiple YAML documents", err)
	}
	if _, err := Load(writeConfig(t, "agent:\n  sample_interval: 5s\n---\n")); err == nil {
		t.Fatal("trailing empty document accepted")
	}
}

func TestSessionActivityModeRemainsAvailable(t *testing.T) {
	_, err := Load(writeConfig(t, "signals:\n  activity_mode: session\n  game_process:\n    enabled: true\n"))
	if err != nil {
		t.Fatalf("legacy session mode rejected: %v", err)
	}
}

func TestLoadRejectsUnknownAndMalformedConfiguration(t *testing.T) {
	tests := map[string]string{
		"unknown field":  "unexpected: true\n",
		"fail open":      "agent:\n  fail_closed: false\n",
		"bad duration":   "agent:\n  sample_interval: soon\n",
		"no providers":   "signals:\n  activity_mode: session\n  logind:\n    enabled: false\n  game_process:\n    enabled: false\n",
		"unsafe command": "signals:\n  logind:\n    command: loginctl\n",
	}
	for name, contents := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Load(writeConfig(t, contents))
			if err == nil {
				t.Fatal("Load() unexpectedly succeeded")
			}
		})
	}
}

func TestKubernetesConfigValidation(t *testing.T) {
	valid := KubernetesConfig{
		APIServer: "https://cluster.example:6443",
		Namespace: "interactive-node-controller",
		Name:      "workstation-1",
		TokenFile: "/run/reporter/token",
		CAFile:    "/run/reporter/ca.crt",
		Timeout:   Duration{Defaults().Reporter.Kubernetes.Timeout.Duration},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	for name, mutate := range map[string]func(*KubernetesConfig){
		"HTTP endpoint":  func(c *KubernetesConfig) { c.APIServer = "http://cluster.example" },
		"endpoint path":  func(c *KubernetesConfig) { c.APIServer = "https://cluster.example/api/v1/nodes" },
		"bad namespace":  func(c *KubernetesConfig) { c.Namespace = "../nodes" },
		"relative token": func(c *KubernetesConfig) { c.TokenFile = "token" },
		// Namespaces are DNS labels, not subdomains.
		"dotted namespace": func(c *KubernetesConfig) { c.Namespace = "interactive.node" },
		"empty name":       func(c *KubernetesConfig) { c.Name = "" },
		"dot name":         func(c *KubernetesConfig) { c.Name = "." },
		"dot-dot name":     func(c *KubernetesConfig) { c.Name = ".." },
		"traversal name":   func(c *KubernetesConfig) { c.Name = "../nodes" },
		"slash name":       func(c *KubernetesConfig) { c.Name = "a/b" },
		"leading dot":      func(c *KubernetesConfig) { c.Name = ".desktop" },
		"trailing dot":     func(c *KubernetesConfig) { c.Name = "desktop." },
		"empty segment":    func(c *KubernetesConfig) { c.Name = "desktop..lan" },
		"uppercase name":   func(c *KubernetesConfig) { c.Name = "Desktop.lan" },
		"segment hyphen":   func(c *KubernetesConfig) { c.Name = "desktop-.lan" },
		"long segment":     func(c *KubernetesConfig) { c.Name = strings.Repeat("a", 64) + ".lan" },
		"name over 253":    func(c *KubernetesConfig) { c.Name = strings.Repeat(strings.Repeat("a", 63)+".", 4)[:254] },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := valid
			mutate(&candidate)
			if err := candidate.Validate(); err == nil {
				t.Fatal("Validate() unexpectedly succeeded")
			}
		})
	}
}

// NodeActivity is a Kubernetes object, so its name is a DNS-1123 subdomain;
// FQDN-style names that match the Node name must be accepted (#120).
func TestKubernetesConfigAcceptsSubdomainNames(t *testing.T) {
	valid := KubernetesConfig{
		APIServer: "https://cluster.example:6443",
		Namespace: "interactive-node-controller",
		TokenFile: "/run/reporter/token",
		CAFile:    "/run/reporter/ca.crt",
		Timeout:   Duration{Defaults().Reporter.Kubernetes.Timeout.Duration},
	}
	max := strings.Repeat(strings.Repeat("a", 63)+".", 4)[:253]
	for _, name := range []string{"desktop.lan", "node-1.example.com", "a.b.c", "1.2", max} {
		t.Run(name[:min(len(name), 32)], func(t *testing.T) {
			candidate := valid
			candidate.Name = name
			if err := candidate.Validate(); err != nil {
				t.Fatalf("Validate(%q) = %v, want nil", name, err)
			}
		})
	}
}

func TestLoadAcceptsDottedReporterName(t *testing.T) {
	path := writeConfig(t, `
reporter:
  mode: kubernetes
  kubernetes:
    api_server: https://kubernetes.example.invalid:6443
    namespace: interactive-node-controller
    name: desktop.lan
    token_file: /var/lib/node-activity-reporter/token
    ca_file: /var/lib/node-activity-reporter/ca.crt
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() = %v", err)
	}
	if cfg.Reporter.Kubernetes.Name != "desktop.lan" {
		t.Fatalf("name = %q", cfg.Reporter.Kubernetes.Name)
	}
}

func writeConfig(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(strings.TrimSpace(contents)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
