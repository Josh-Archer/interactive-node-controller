package engine

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	v1alpha1 "github.com/Josh-Archer/interactive-node-controller/api/v1alpha1"
	"github.com/Josh-Archer/interactive-node-controller/internal/reporter"
	"github.com/Josh-Archer/interactive-node-controller/internal/signals"
)

func TestEvaluatorDebouncePrecedenceAndGeneration(t *testing.T) {
	evaluator := New(time.Minute, DebounceSamples{Game: 1, Interactive: 2, Idle: 2})
	now := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)

	status := evaluator.Next(observe(signals.ActivityGame), now)
	assertStatus(t, status, reporter.StateActive, signals.ActivityGame, 1)

	status = evaluator.Next(observe(signals.ActivityInteractive), now.Add(time.Second))
	assertStatus(t, status, reporter.StateActive, signals.ActivityGame, 1)

	status = evaluator.Next(observe(signals.ActivityInteractive), now.Add(2*time.Second))
	assertStatus(t, status, reporter.StateActive, signals.ActivityInteractive, 2)

	status = evaluator.Next(observe(signals.ActivityIdle), now.Add(3*time.Second))
	assertStatus(t, status, reporter.StateActive, signals.ActivityInteractive, 2)
	status = evaluator.Next(observe(signals.ActivityIdle), now.Add(4*time.Second))
	assertStatus(t, status, reporter.StateIdle, signals.ActivityIdle, 3)
}

func TestEvaluatorUnknownThenStaleFailClosed(t *testing.T) {
	evaluator := New(10*time.Second, DebounceSamples{Game: 1, Interactive: 1, Idle: 1})
	now := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	status := evaluator.Next(observe(signals.ActivityIdle), now)
	assertStatus(t, status, reporter.StateIdle, signals.ActivityIdle, 1)

	unknown := []signals.Observation{{Provider: "logind", Activity: signals.ActivityUnknown, Reason: "unavailable"}}
	status = evaluator.Next(unknown, now.Add(5*time.Second))
	assertStatus(t, status, reporter.StateUnknown, signals.ActivityUnknown, 2)
	if !status.FailClosed || !status.ObservedAt.Equal(now) {
		t.Fatalf("unknown status lost fail-closed/last-observation semantics: %#v", status)
	}
	status = evaluator.Next(unknown, now.Add(11*time.Second))
	assertStatus(t, status, reporter.StateStale, signals.ActivityUnknown, 3)
	if !status.HeartbeatAt.Equal(now.Add(11 * time.Second)) {
		t.Fatalf("heartbeat = %s", status.HeartbeatAt)
	}
}

func TestInitialDebounceIsExplicitUnknown(t *testing.T) {
	evaluator := New(time.Minute, DebounceSamples{Game: 1, Interactive: 2, Idle: 3})
	status := evaluator.Next(observe(signals.ActivityInteractive), time.Now())
	assertStatus(t, status, reporter.StateUnknown, signals.ActivityUnknown, 1)
}

func observe(activity signals.Activity) []signals.Observation {
	return []signals.Observation{{Provider: "test", Activity: activity, Reason: "test observation"}}
}

func assertStatus(t *testing.T, got reporter.Status, state reporter.State, activity signals.Activity, generation int64) {
	t.Helper()
	if got.State != state || got.Activity != v1alpha1.Activity(activity) || got.Generation != generation {
		t.Fatalf("status = state %q activity %q generation %d; want %q %q %d", got.State, got.Activity, got.Generation, state, activity, generation)
	}
}

func staleUnknown() []signals.Observation {
	return []signals.Observation{{Provider: "test", Activity: signals.ActivityUnknown, Reason: "unavailable"}}
}

func TestRecoveryAfterStaleRequiresFullDebounce(t *testing.T) {
	samples := DebounceSamples{Game: 1, Interactive: 2, Idle: 3}
	start := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	establish := func(activity signals.Activity, count int) (*Evaluator, time.Time) {
		e := New(10*time.Second, samples)
		now := start
		for i := 0; i < count; i++ {
			e.Next(observe(activity), now)
			now = now.Add(time.Second)
		}
		status := e.Next(staleUnknown(), now.Add(30*time.Second))
		if status.State != reporter.StateStale {
			t.Fatalf("setup: state = %q, want stale", status.State)
		}
		return e, now.Add(31 * time.Second)
	}

	t.Run("idle needs three samples", func(t *testing.T) {
		e, now := establish(signals.ActivityIdle, 3)
		for i := 1; i <= 2; i++ {
			s := e.Next(observe(signals.ActivityIdle), now)
			if s.State != reporter.StateUnknown || s.Activity != v1alpha1.Activity(signals.ActivityUnknown) {
				t.Fatalf("sample %d: state %q activity %q, want unknown", i, s.State, s.Activity)
			}
			now = now.Add(time.Second)
		}
		s := e.Next(observe(signals.ActivityIdle), now)
		if s.State != reporter.StateIdle {
			t.Fatalf("third sample: state %q, want idle", s.State)
		}
	})
	t.Run("interactive needs two samples", func(t *testing.T) {
		e, now := establish(signals.ActivityInteractive, 2)
		if s := e.Next(observe(signals.ActivityInteractive), now); s.State != reporter.StateUnknown {
			t.Fatalf("first sample: state %q, want unknown", s.State)
		}
		if s := e.Next(observe(signals.ActivityInteractive), now.Add(time.Second)); s.State != reporter.StateActive {
			t.Fatalf("second sample: state %q, want active", s.State)
		}
	})
	t.Run("game stays immediate", func(t *testing.T) {
		e, now := establish(signals.ActivityIdle, 3)
		if s := e.Next(observe(signals.ActivityGame), now); s.State != reporter.StateActive || s.Activity != v1alpha1.Activity(signals.ActivityGame) {
			t.Fatalf("state %q activity %q, want active game", s.State, s.Activity)
		}
	})
}

func TestShortUnknownBlipKeepsEstablishedActivity(t *testing.T) {
	e := New(time.Minute, DebounceSamples{Game: 1, Interactive: 2, Idle: 3})
	now := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		e.Next(observe(signals.ActivityIdle), now)
		now = now.Add(time.Second)
	}
	if s := e.Next(staleUnknown(), now); s.State != reporter.StateUnknown {
		t.Fatalf("blip state = %q, want unknown", s.State)
	}
	if s := e.Next(observe(signals.ActivityIdle), now.Add(time.Second)); s.State != reporter.StateIdle {
		t.Fatalf("recovery after blip = %q, want idle", s.State)
	}
}

func TestEvaluatorBoundsReasonToCRDLimit(t *testing.T) {
	evaluator := New(time.Minute, DebounceSamples{Game: 1, Interactive: 1, Idle: 1})
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	long := strings.Repeat("x", 4000)
	status := evaluator.Next([]signals.Observation{{Provider: "nvidia", Activity: signals.ActivityUnknown, Reason: long}}, now)
	if len(status.Reason) > v1alpha1.MaxStatusReasonLength {
		t.Fatalf("reason is %d bytes, over the %d-byte CRD limit", len(status.Reason), v1alpha1.MaxStatusReasonLength)
	}
	if !strings.HasPrefix(status.Reason, "nvidia: xxx") || !strings.HasSuffix(status.Reason, reasonTruncatedSuffix) {
		t.Fatalf("truncated reason lost its prefix or marker: %q...%q", status.Reason[:20], status.Reason[len(status.Reason)-20:])
	}
	if status.State != reporter.StateUnknown || !status.FailClosed {
		t.Fatalf("bounding the reason changed fail-closed semantics: %#v", status)
	}
}

func TestBoundReason(t *testing.T) {
	short := "game-process: process name \"game\" matched (pid 1)"
	if got := boundReason(short); got != short {
		t.Fatalf("short reason changed: %q", got)
	}
	exact := strings.Repeat("a", v1alpha1.MaxStatusReasonLength)
	if got := boundReason(exact); got != exact {
		t.Fatalf("reason at the limit was truncated")
	}
	// A multi-byte rune straddling the cut must not be split.
	cut := v1alpha1.MaxStatusReasonLength - len(reasonTruncatedSuffix)
	multi := strings.Repeat("a", cut-1) + "é" + strings.Repeat("b", 100)
	got := boundReason(multi)
	if !utf8.ValidString(got) || len(got) > v1alpha1.MaxStatusReasonLength {
		t.Fatalf("multi-byte cut produced invalid or oversized reason (%d bytes)", len(got))
	}
	if got != strings.Repeat("a", cut-1)+reasonTruncatedSuffix {
		t.Fatalf("unexpected cut: %q", got[len(got)-30:])
	}
	// Invalid UTF-8 earlier in the reason must not empty the result.
	invalid := "\xff" + strings.Repeat("c", 2000)
	if got := boundReason(invalid); len(got) != v1alpha1.MaxStatusReasonLength || !strings.HasPrefix(got, "\xffccc") {
		t.Fatalf("invalid UTF-8 prefix broke truncation: %d bytes", len(got))
	}
}
