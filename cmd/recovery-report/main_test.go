package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Josh-Archer/interactive-node-controller/internal/recovery"
)

func TestRun(t *testing.T) {
	validReport := passingKindReport()
	valid := append(mustJSON(t, validReport), '\n')

	inconsistent := passingKindReport()
	markEvictionAsRecovery(&inconsistent)

	claimed := passingKindReport()
	claimed.PerformanceClaimed = true

	unknown := bytes.Replace(valid, []byte(`"evictionAccepted"`), []byte(`"evictionAcepted"`), 1)
	if bytes.Equal(unknown, valid) {
		t.Fatal("valid bundle has no evictionAccepted field to mistype")
	}
	trailing := append(append([]byte(nil), valid...), []byte(`{"extra":true}`)...)

	accepted := fmt.Sprintf("report accepted environment=%s performanceClaimed=%v scenarios=%d\n", validReport.Environment, validReport.PerformanceClaimed, len(validReport.Scenarios))
	tests := []struct {
		name    string
		args    []string
		body    []byte
		missing bool
		want    int
		stdout  string
		stderr  string
	}{
		{name: "valid bundle", body: valid, want: 0, stdout: accepted},
		{name: "inconsistent bundle", body: mustJSON(t, inconsistent), want: 1, stderr: "eviction acceptance cannot satisfy recovery"},
		{name: "unknown field", body: unknown, want: 1, stderr: `json: unknown field "evictionAcepted"`},
		{name: "trailing data", body: trailing, want: 1, stderr: "trailing data after JSON value"},
		{name: "missing file", missing: true, want: 1, stderr: "read report:"},
		{name: "bad usage", args: []string{"recovery-report", "-file", "report.json"}, want: 2, stderr: "usage: recovery-report -report path.json"},
		{name: "performance-claimed Kind report", body: mustJSON(t, claimed), want: 1, stderr: "performanceClaimed is valid only for a live-gitops report"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := tt.args
			if tt.missing {
				args = []string{"recovery-report", "-report", filepath.Join(t.TempDir(), "missing.json")}
			} else if tt.body != nil {
				path := filepath.Join(t.TempDir(), "report.json")
				if err := os.WriteFile(path, tt.body, 0o600); err != nil {
					t.Fatal(err)
				}
				args = []string{"recovery-report", "-report", path}
			}
			var stdout, stderr bytes.Buffer
			code := run(args, &stdout, &stderr)
			if code != tt.want {
				t.Fatalf("exit %d, want %d\nstdout: %s\nstderr: %s", code, tt.want, stdout.String(), stderr.String())
			}
			if stdout.String() != tt.stdout {
				t.Fatalf("stdout = %q, want %q", stdout.String(), tt.stdout)
			}
			if tt.stderr != "" && !strings.Contains(stderr.String(), tt.stderr) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tt.stderr)
			}
			if tt.want == 0 && stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want empty", stderr.String())
			}
		})
	}
}

func mustJSON(t *testing.T, report recovery.Report) []byte {
	t.Helper()
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func markEvictionAsRecovery(report *recovery.Report) {
	for i := range report.Scenarios {
		if report.Scenarios[i].Name != recovery.ScenarioIdleToInteractive {
			continue
		}
		for j := range report.Scenarios[i].Samples {
			if report.Scenarios[i].Samples[j].Phase == recovery.PhaseEviction {
				report.Scenarios[i].Samples[j].SatisfiesRecovery = true
			}
		}
	}
}

func passingKindReport() recovery.Report {
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	report := recovery.Report{
		SchemaVersion:            recovery.SchemaVersion,
		Environment:              recovery.EnvKind,
		DetectionScope:           recovery.DetectionScopeController,
		Budget:                   recovery.DefaultBudget(),
		PerformedAt:              now,
		ClusterContext:           "kind-inc-recovery",
		NodeName:                 "inc-recovery-control-plane",
		Controller:               "in-process",
		GPUEvidence:              "kind has no GPU; device plugin and host samples were not collected",
		DesktopEvidence:          "kind has no desktop session",
		UnrelatedTaintPreserved:  true,
		ProtectedNamespaces:      []recovery.NamespaceSnapshot{{Namespace: "kube-system", PodUIDs: []string{"uid-a", "uid-b"}}},
		ProtectedNamespacesAfter: []recovery.NamespaceSnapshot{{Namespace: "kube-system", PodUIDs: []string{"uid-b", "uid-a"}}},
		WorkloadCatalog:          recovery.Catalog(),
		LiveRunRemaining:         recovery.KindLiveRunRemaining(),
	}
	for _, name := range recovery.RequiredScenarios() {
		report.Scenarios = append(report.Scenarios, passingScenario(name, now))
	}
	return report
}

func passingScenario(name string, now time.Time) recovery.ScenarioResult {
	scenario := recovery.ScenarioResult{Name: name, Workloads: baseWorkloads(name)}
	switch name {
	case recovery.ScenarioReturnToIdle:
		scenario.Samples = []recovery.PhaseSample{
			timedSample(name, recovery.PhaseDetection, recovery.TriggerSyntheticStatus, recovery.ExpectedObserved, "condition=host is idle", false, nil, now),
			timedSample(name, recovery.PhaseAdmissionReopen, recovery.TriggerSyntheticStatus, recovery.ExpectedReopened, "schedulable=true", false, nil, now),
			inactiveSample(name, recovery.PhaseEviction, recovery.TriggerSyntheticStatus),
			inactiveSample(name, recovery.PhaseRelease, recovery.TriggerSyntheticStatus),
		}
	case recovery.ScenarioControllerRestart:
		scenario.Samples = []recovery.PhaseSample{
			timedSample(name, recovery.PhaseLeaderElection, recovery.TriggerLeaderCancelled, recovery.ExpectedObserved, "new leader elected", false, nil, now),
			timedSample(name, recovery.PhaseLeaderRestore, recovery.TriggerDrift, recovery.ExpectedObserved, "managed taint restored", false, nil, now),
			timedSample(name, recovery.PhaseDetection, recovery.TriggerSyntheticStatus, recovery.ExpectedObserved, "condition=host is running an active game", false, nil, now),
			timedSample(name, recovery.PhaseAdmission, recovery.TriggerSyntheticStatus, recovery.ExpectedObserved, "admission closed", false, nil, now),
			timedSample(name, recovery.PhaseEviction, recovery.TriggerSyntheticStatus, recovery.ExpectedObserved, recovery.EvidenceDeletionTimestamp, false, nil, now),
			satisfyingRelease(name, recovery.TriggerSyntheticStatus, "pod-absent requests-dropped", now),
		}
	case recovery.ScenarioPDB:
		scenario.Blocked = []recovery.BlockedCase{{
			Workload: recovery.WorkloadPDB, Reason: "pdb", Evidence: recovery.EvidencePDB + " " + recovery.EvidenceStillBound,
		}}
		scenario.Samples = []recovery.PhaseSample{
			timedSample(name, recovery.PhaseDetection, recovery.TriggerSyntheticStatus, recovery.ExpectedObserved, "condition=host is interactive", false, nil, now),
			timedSample(name, recovery.PhaseAdmission, recovery.TriggerSyntheticStatus, recovery.ExpectedObserved, "admission closed", false, nil, now),
			timedSample(name, recovery.PhaseEviction, recovery.TriggerSyntheticStatus, recovery.ExpectedBlocked, recovery.EvidenceTimestampAbsent+" "+recovery.EvidencePDB, false, nil, now),
			timedSample(name, recovery.PhaseRelease, recovery.TriggerSyntheticStatus, recovery.ExpectedBlocked, recovery.EvidenceStillBound, false, nil, now),
			timedSample(name, recovery.PhaseEviction, recovery.TriggerPDBDeleted, recovery.ExpectedObserved, recovery.EvidenceDeletionTimestamp, false, nil, now),
			satisfyingRelease(name, recovery.TriggerPDBDeleted, recovery.EvidencePodAbsent+" "+recovery.EvidenceRequestsDropped+" "+recovery.EvidenceAfterPDBRemoved, now),
		}
	case recovery.ScenarioScheduledLead:
		start := now.Add(time.Minute)
		scenario.LeadTime = recovery.JSONDuration(50 * time.Second)
		scenario.WindowStart = &start
		scenario.Samples = recoverySamples(name, recovery.TriggerLeadBoundary, now)
	default:
		scenario.Samples = recoverySamples(name, recovery.TriggerSyntheticStatus, now)
		if name == recovery.ScenarioReporterFailure {
			for i := range scenario.Samples {
				scenario.Samples[i].Trigger = recovery.TriggerReporterStopped
			}
		}
	}
	return scenario
}

func recoverySamples(scenario, trigger string, now time.Time) []recovery.PhaseSample {
	return []recovery.PhaseSample{
		timedSample(scenario, recovery.PhaseDetection, trigger, recovery.ExpectedObserved, "controller condition observed", false, nil, now),
		timedSample(scenario, recovery.PhaseAdmission, trigger, recovery.ExpectedObserved, "taint and unschedulable probe", false, nil, now),
		timedSample(scenario, recovery.PhaseEviction, trigger, recovery.ExpectedObserved, recovery.EvidenceDeletionTimestamp, false, nil, now),
		satisfyingRelease(scenario, trigger, recovery.EvidencePodAbsent+" "+recovery.EvidenceRequestsDropped, now),
	}
}

func baseWorkloads(scenario string) []recovery.WorkloadObservation {
	lossyEvict := scenario == recovery.ScenarioIdleToInteractive || scenario == recovery.ScenarioIdleToGame || scenario == recovery.ScenarioScheduledLead || scenario == recovery.ScenarioReporterFailure || scenario == recovery.ScenarioControllerRestart || scenario == recovery.ScenarioPDB
	standardEvict := scenario == recovery.ScenarioIdleToGame || scenario == recovery.ScenarioControllerRestart
	workloads := []recovery.WorkloadObservation{
		workloadObs(recovery.WorkloadLossy, lossyEvict, ""),
		workloadObs(recovery.WorkloadStandard, standardEvict, ""),
		workloadObs(recovery.WorkloadProtected, false, ""),
		workloadObs(recovery.WorkloadPinned, false, ""),
	}
	if scenario == recovery.ScenarioPDB {
		workloads = append(workloads, workloadObs(recovery.WorkloadPDB, false, "blocked"), workloadObs(recovery.WorkloadPDB, true, "cleared"))
	}
	return workloads
}

func workloadObs(name string, evicted bool, stage string) recovery.WorkloadObservation {
	profile, _ := recovery.Lookup(name)
	uid := name + "-before"
	after, phase, holds := uid, "Running", true
	if evicted {
		after, phase, holds = "", "Absent", false
	}
	return recovery.WorkloadObservation{
		Name: profile.Name, Role: profile.Role, Disposable: profile.Disposable, OptedIn: profile.OptedIn,
		Lossy: profile.Lossy, Pinned: profile.Pinned, CPUMillis: profile.CPUMillis, MemoryBytes: profile.MemoryBytes,
		UIDBefore: uid, UIDAfter: after, PhaseAfter: phase, HoldsResourcesAfter: holds, EvictedDuringScenario: evicted, Stage: stage,
	}
}

func timedSample(scenario, phase, trigger, expected, evidence string, satisfies bool, gap *int64, at time.Time) recovery.PhaseSample {
	observed := at.Add(time.Second)
	duration := int64(1000)
	return recovery.PhaseSample{
		Phase: phase, Applicable: true, Expected: expected, Trigger: trigger, TriggerAt: at, ObservedAt: &observed,
		DurationMillis: &duration, Budget: recovery.JSONDuration(recovery.AllowedBudget(recovery.DefaultBudget(), scenario, phase)),
		WithinBudget: true, SatisfiesRecovery: satisfies, AcceptanceGapMillis: gap, Evidence: evidence,
	}
}

func satisfyingRelease(scenario, trigger, evidence string, at time.Time) recovery.PhaseSample {
	gap := int64(3000)
	return timedSample(scenario, recovery.PhaseRelease, trigger, recovery.ExpectedObserved, evidence, true, &gap, at)
}

func inactiveSample(scenario, phase, trigger string) recovery.PhaseSample {
	return recovery.PhaseSample{
		Phase: phase, Expected: recovery.ExpectedAbsent, Trigger: trigger, Budget: recovery.JSONDuration(recovery.AllowedBudget(recovery.DefaultBudget(), scenario, phase)),
		WithinBudget: true, Evidence: recovery.EvidenceUIDUnchanged,
	}
}
