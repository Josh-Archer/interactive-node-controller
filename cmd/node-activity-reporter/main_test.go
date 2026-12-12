package main

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Josh-Archer/interactive-node-controller/internal/config"
	"github.com/Josh-Archer/interactive-node-controller/internal/engine"
	"github.com/Josh-Archer/interactive-node-controller/internal/reporter"
	"github.com/Josh-Archer/interactive-node-controller/internal/signals"
)

func TestBuildProvidersUsesSelectedActivityMode(t *testing.T) {
	cfg := config.Defaults()
	cfg.Signals.GameProcess.ProcRoot = "/fake-proc"
	providers := buildProviders(cfg)
	if len(providers) != 1 || providers[0].Name() != "game-process" {
		t.Fatalf("game mode providers = %#v, want only game-process", providers)
	}
	if _, ok := providers[0].(signals.ProcessProvider); !ok {
		t.Fatalf("game mode provider type = %T, want signals.ProcessProvider", providers[0])
	}

	cfg.Signals.ActivityMode = "session"
	providers = buildProviders(cfg)
	if len(providers) != 1 || providers[0].Name() != "logind" {
		t.Fatalf("session mode providers = %#v, want legacy logind provider", providers)
	}
}

func TestShouldReport(t *testing.T) {
	base := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	const heartbeat, sample = 15 * time.Second, 5 * time.Second
	tests := []struct {
		name       string
		now        time.Time
		last       time.Time
		lastGen    int64
		gen        int64
		heartbeat  time.Duration
		sample     time.Duration
		wantReport bool
	}{
		{"first report", base, time.Time{}, 0, 1, heartbeat, sample, true},
		{"generation change reports immediately", base.Add(time.Second), base, 1, 2, heartbeat, sample, true},
		{"not yet due", base.Add(5 * time.Second), base, 1, 1, heartbeat, sample, false},
		{"two ticks in, still not due", base.Add(10*time.Second + 300*time.Microsecond), base, 1, 1, heartbeat, sample, false},
		{"exactly due", base.Add(15 * time.Second), base, 1, 1, heartbeat, sample, true},
		{"tick lands early by jitter still reports", base.Add(15*time.Second - 200*time.Microsecond), base, 1, 1, heartbeat, sample, true},
		{"equal heartbeat and sample with early tick", base.Add(5*time.Second - time.Millisecond), base, 1, 1, 5 * time.Second, 5 * time.Second, true},
		{"overdue", base.Add(time.Minute), base, 1, 1, heartbeat, sample, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldReport(tt.now, tt.last, tt.lastGen, tt.gen, tt.heartbeat, tt.sample); got != tt.wantReport {
				t.Fatalf("shouldReport() = %v, want %v", got, tt.wantReport)
			}
		})
	}
}

// With heartbeat == 2x sample, the real ticker loop must heartbeat on every
// second tick, never every third.
func TestReportLoopHeartbeatCadenceUnderTickerJitter(t *testing.T) {
	cfg := config.Defaults()
	cfg.Agent.SampleInterval.Duration = 20 * time.Millisecond
	cfg.Agent.HeartbeatInterval.Duration = 40 * time.Millisecond
	rec := &recordingReporter{}
	ctx, cancel := context.WithTimeout(context.Background(), 1010*time.Millisecond)
	defer cancel()
	evaluator := engine.New(time.Minute, engine.DebounceSamples{Game: 1, Interactive: 1, Idle: 1})
	provider := fixedProvider{}
	if err := reportLoop(ctx, cfg, []signals.Provider{provider}, rec, evaluator); err != nil {
		t.Fatal(err)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	// ~1s at one report per 40ms is ~25; skipped ticks would drop it to ~17.
	if len(rec.times) < 22 {
		t.Fatalf("got %d reports in 1s, want at least 22 (heartbeat every 40ms)", len(rec.times))
	}
	for i := 1; i < len(rec.times); i++ {
		if gap := rec.times[i].Sub(rec.times[i-1]); gap > 70*time.Millisecond {
			t.Fatalf("gap between heartbeats %d and %d was %s, want about 40ms", i-1, i, gap)
		}
	}
}

type fixedProvider struct{}

func (fixedProvider) Name() string { return "fixed" }
func (fixedProvider) Observe(context.Context) (signals.Activity, string, error) {
	return signals.ActivityIdle, "idle", nil
}

type recordingReporter struct {
	mu    sync.Mutex
	times []time.Time
}

func (r *recordingReporter) Report(_ context.Context, _ reporter.Status) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.times = append(r.times, time.Now())
	return nil
}
