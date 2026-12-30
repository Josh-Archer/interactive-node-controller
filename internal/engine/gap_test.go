package engine

import (
	"testing"
	"time"

	v1alpha1 "github.com/Josh-Archer/interactive-node-controller/api/v1alpha1"
	"github.com/Josh-Archer/interactive-node-controller/internal/reporter"
	"github.com/Josh-Archer/interactive-node-controller/internal/signals"
)

func TestSuccessfulSampleAfterStaleGapRequiresFullDebounce(t *testing.T) {
	start := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	samples := DebounceSamples{Game: 1, Interactive: 2, Idle: 3}
	cases := []struct {
		name     string
		initial  signals.Activity
		next     signals.Activity
		required int
	}{
		{"idle stays idle", signals.ActivityIdle, signals.ActivityIdle, 3},
		{"interactive stays interactive", signals.ActivityInteractive, signals.ActivityInteractive, 2},
		{"game to idle", signals.ActivityGame, signals.ActivityIdle, 3},
		{"idle to game", signals.ActivityIdle, signals.ActivityGame, 1},
	}
	for _, gap := range []time.Duration{time.Minute, 5 * time.Minute} {
		for _, tc := range cases {
			t.Run(tc.name+"/"+gap.String(), func(t *testing.T) {
				e := New(time.Minute, samples)
				now := start
				for i := 0; i < 3; i++ {
					e.Next(observe(tc.initial), now)
					now = now.Add(5 * time.Second)
				}
				last := now.Add(-5 * time.Second)
				resume := last.Add(gap)
				for i := 1; i <= tc.required; i++ {
					s := e.Next(observe(tc.next), resume.Add(time.Duration(i-1)*5*time.Second))
					if !s.FailClosed {
						t.Fatalf("sample %d is not fail-closed: %#v", i, s)
					}
					if i < tc.required {
						if s.State != reporter.StateUnknown || s.Activity != v1alpha1.Activity(signals.ActivityUnknown) {
							t.Fatalf("sample %d: state %q activity %q, want unknown", i, s.State, s.Activity)
						}
					} else if s.State != stateFor(tc.next) || s.Activity != v1alpha1.Activity(tc.next) {
						t.Fatalf("sample %d: state %q activity %q, want %q", i, s.State, s.Activity, tc.next)
					}
				}
			})
		}
	}
}

func TestStaleGapDiscardsPendingSamples(t *testing.T) {
	start := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	e := New(time.Minute, DebounceSamples{Game: 1, Interactive: 2, Idle: 3})
	e.Next(observe(signals.ActivityGame), start)
	e.Next(observe(signals.ActivityIdle), start.Add(5*time.Second))
	last := start.Add(10 * time.Second)
	e.Next(observe(signals.ActivityIdle), last)

	resume := last.Add(2 * time.Minute)
	for i := 1; i <= 3; i++ {
		s := e.Next(observe(signals.ActivityIdle), resume.Add(time.Duration(i-1)*5*time.Second))
		want := reporter.StateUnknown
		if i == 3 {
			want = reporter.StateIdle
		}
		if s.State != want {
			t.Fatalf("sample %d: state %q, want %q (%s)", i, s.State, want, s.Reason)
		}
	}
}

func TestSuccessfulSampleBeforeStaleGapKeepsActivity(t *testing.T) {
	start := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	e := New(time.Minute, DebounceSamples{Game: 1, Interactive: 2, Idle: 3})
	for i := 0; i < 3; i++ {
		e.Next(observe(signals.ActivityIdle), start.Add(time.Duration(i)*time.Second))
	}
	last := start.Add(2 * time.Second)
	s := e.Next(observe(signals.ActivityIdle), last.Add(time.Minute-time.Nanosecond))
	assertStatus(t, s, reporter.StateIdle, signals.ActivityIdle, 2)
}
