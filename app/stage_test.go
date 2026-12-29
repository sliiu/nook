package app

import (
	"path/filepath"
	"testing"
	"time"
)

type fakeStageDriver struct {
	opens  []StageRequest
	closed int
	active bool
}

func (f *fakeStageDriver) Open(req StageRequest) error {
	f.opens = append(f.opens, req)
	f.active = true
	return nil
}

func (f *fakeStageDriver) Close() {
	f.closed++
	f.active = false
}

func (f *fakeStageDriver) Active() bool { return f.active }

type fakeAssetCache struct {
	urls []string
}

func (f *fakeAssetCache) CacheAsset(rawURL string) (string, error) {
	f.urls = append(f.urls, rawURL)
	return "http://127.0.0.1:12345/assets/test.mp4", nil
}

func TestShouldFireScheduleWindowAndNoSleepCatchup(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	fireAt := time.Date(2026, time.December, 31, 23, 59, 50, 0, loc)
	cutoffMs := int64(55_000)

	cases := []struct {
		name  string
		now   time.Time
		fired bool
		want  bool
	}{
		{"1s before", fireAt.Add(-time.Second), false, false},
		{"exact start", fireAt, false, true},
		{"mid window", fireAt.Add(10 * time.Second), false, true},
		{"just before cutoff", fireAt.Add(54 * time.Second), false, true},
		{"at cutoff (no sleep catch-up)", fireAt.Add(55 * time.Second), false, false},
		{"next morning (no sleep catch-up)", fireAt.Add(8 * time.Hour), false, false},
		{"already fired", fireAt.Add(2 * time.Second), true, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ShouldFireSchedule(tc.now, fireAt.UnixMilli(), cutoffMs, tc.fired); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestControlStageLifecycleAndSchedule(t *testing.T) {
	dir := t.TempDir()
	schedPath := filepath.Join(dir, "stage-schedules.json")
	drv := &fakeStageDriver{}
	cache := &fakeAssetCache{}

	c := &Control{}
	AttachStage(c, drv, cache, schedPath)

	// Open & Close generic stage
	st, err := c.OpenStage(StageRequest{HTML: "<html><body>hi</body></html>", DurationMs: 5000})
	if err != nil || !st.Active {
		t.Fatalf("OpenStage failed: st=%+v err=%v", st, err)
	}
	c.CloseStage()
	if c.StageStatus().Active || drv.closed != 1 {
		t.Fatalf("CloseStage did not close active stage")
	}

	// Schedule one-shot stage with asset prefetch
	fireAt := time.Date(2026, time.December, 31, 23, 59, 50, 0, time.UTC)
	err = c.ScheduleStage(StageSchedule{
		ID:        "test-event",
		FireAtMs:  fireAt.UnixMilli(),
		CutoffMs:  55_000,
		Stage:     StageRequest{HTML: "<html><body>scheduled</body></html>"},
		AssetURLs: []string{"https://example.com/demo.mp4"},
	})
	if err != nil {
		t.Fatalf("ScheduleStage: %v", err)
	}
	if len(cache.urls) != 1 || cache.urls[0] != "https://example.com/demo.mp4" {
		t.Fatalf("expected prefetch of asset URL, got %v", cache.urls)
	}

	// Should not fire before window, should fire once inside window, never twice.
	c.checkStageSchedules(fireAt.Add(-time.Second))
	if len(drv.opens) != 1 {
		t.Fatalf("fired too early: %d opens", len(drv.opens))
	}
	c.checkStageSchedules(fireAt.Add(2 * time.Second))
	if len(drv.opens) != 2 {
		t.Fatalf("expected scheduled stage to open, got %d opens", len(drv.opens))
	}
	c.checkStageSchedules(fireAt.Add(3 * time.Second))
	if len(drv.opens) != 2 {
		t.Fatalf("expected one-shot schedule not to refire, got %d opens", len(drv.opens))
	}

	// Re-attaching from disk preserves fired state.
	drv2 := &fakeStageDriver{}
	c2 := &Control{}
	AttachStage(c2, drv2, cache, schedPath)
	c2.checkStageSchedules(fireAt.Add(4 * time.Second))
	if len(drv2.opens) != 0 {
		t.Fatalf("expected persisted fired flag to prevent refire after restart")
	}
}
