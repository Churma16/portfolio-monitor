package monitor

import (
	"testing"
	"time"
)

func boolPtr(v bool) *bool { return &v }

func TestParseTargets(t *testing.T) {
	got := ParseTargets(" Laravel API=https://api-laravel.churma.codes/api/health , Go API=https://api-go.churma.codes/api/health ,, ,orphan-url ,bad=")

	want := []Target{
		{Name: "Laravel API", URL: "https://api-laravel.churma.codes/api/health"},
		{Name: "Go API", URL: "https://api-go.churma.codes/api/health"},
		{Name: "orphan-url", URL: "orphan-url"},
	}

	if len(got) != len(want) {
		t.Fatalf("expected %d targets, got %d: %+v", len(want), len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("target %d: expected %+v, got %+v", i, want[i], got[i])
		}
	}

	if empty := ParseTargets(""); len(empty) != 0 {
		t.Errorf("expected no targets for empty input, got %+v", empty)
	}
}

func TestHealthStore_RecordAndStatus(t *testing.T) {
	store := NewHealthStore()
	day1 := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 1, 11, 12, 0, 0, 0, time.UTC)

	store.Record([]ProbeResult{
		{Name: "Laravel API", Up: true, LatencyMs: 42.123, RedisAlive: boolPtr(true), CheckedAt: day1},
		{Name: "Go API", Up: true, LatencyMs: 8, RedisAlive: boolPtr(true), CheckedAt: day1},
	}, day1)

	store.Record([]ProbeResult{
		{Name: "Laravel API", Up: true, LatencyMs: 50, RedisAlive: boolPtr(true), CheckedAt: day2},
		{Name: "Go API", Up: false, LatencyMs: 0, CheckedAt: day2},
	}, day2)

	status := store.Status()

	if len(status.UptimeDays) != UptimeWindowDays {
		t.Fatalf("expected %d uptime days, got %d", UptimeWindowDays, len(status.UptimeDays))
	}
	if status.UptimeDays[UptimeWindowDays-2] != LevelOK {
		t.Errorf("expected day1 (2/2) to be ok, got %q", status.UptimeDays[UptimeWindowDays-2])
	}
	if status.UptimeDays[UptimeWindowDays-1] != LevelBad {
		t.Errorf("expected day2 (1/2) to be bad, got %q", status.UptimeDays[UptimeWindowDays-1])
	}
	if status.UptimeDays[0] != LevelNoData {
		t.Errorf("expected oldest day to be nodata, got %q", status.UptimeDays[0])
	}

	if status.UptimeSamples != 4 {
		t.Errorf("expected 4 backend samples, got %d", status.UptimeSamples)
	}
	if status.UptimePct != 75 {
		t.Errorf("expected uptime 75%%, got %v", status.UptimePct)
	}

	if len(status.Services) != 3 {
		t.Fatalf("expected 3 services (2 backends + redis), got %d: %+v", len(status.Services), status.Services)
	}
	if status.Services[0].Name != "Laravel API" || !status.Services[0].Up {
		t.Errorf("expected Laravel API up first, got %+v", status.Services[0])
	}
	if status.Services[1].Name != "Go API" || status.Services[1].Up {
		t.Errorf("expected Go API down second, got %+v", status.Services[1])
	}
	if status.Services[2].Name != RedisServiceName || !status.Services[2].Up {
		t.Errorf("expected Redis up last, got %+v", status.Services[2])
	}
}

func TestHealthStore_RedisDownWhenAnyBackendReportsFalse(t *testing.T) {
	store := NewHealthStore()
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)

	store.Record([]ProbeResult{
		{Name: "Laravel API", Up: true, RedisAlive: boolPtr(true), CheckedAt: now},
		{Name: "Go API", Up: true, RedisAlive: boolPtr(false), CheckedAt: now},
	}, now)

	status := store.Status()
	var redis *ServiceStatus
	for i := range status.Services {
		if status.Services[i].Name == RedisServiceName {
			redis = &status.Services[i]
		}
	}
	if redis == nil {
		t.Fatal("expected a Redis service row")
	}
	if redis.Up {
		t.Error("expected Redis to be down when a backend reports redis_alive=false")
	}
}

func TestHealthStore_RedisGoesDownWhenNoBackendReports(t *testing.T) {
	store := NewHealthStore()
	t1 := time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 2, 2, 0, 0, 30, 0, time.UTC)

	// First batch: a backend reports redis_alive=true, so Redis appears up.
	store.Record([]ProbeResult{
		{Name: "Laravel API", Up: true, RedisAlive: boolPtr(true), CheckedAt: t1},
	}, t1)

	// Second batch: the backend is down, so no redis_alive signal arrives.
	// Redis must not stay stale-up.
	store.Record([]ProbeResult{
		{Name: "Laravel API", Up: false, CheckedAt: t2},
	}, t2)

	status := store.Status()
	var redis *ServiceStatus
	for i := range status.Services {
		if status.Services[i].Name == RedisServiceName {
			redis = &status.Services[i]
		}
	}
	if redis == nil {
		t.Fatal("expected a Redis service row once it was reported")
	}
	if redis.Up {
		t.Error("expected Redis to be down when no backend reports redis_alive")
	}
}

func TestHealthStore_RedisAbsentUntilReported(t *testing.T) {
	store := NewHealthStore()
	now := time.Date(2026, 2, 3, 0, 0, 0, 0, time.UTC)

	// Backends that never expose redis_alive should not spawn a phantom row.
	store.Record([]ProbeResult{{Name: "Laravel API", Up: true, CheckedAt: now}}, now)

	for _, svc := range store.Status().Services {
		if svc.Name == RedisServiceName {
			t.Fatal("did not expect a Redis row before any backend reported redis_alive")
		}
	}
}

func TestHealthStore_NoData(t *testing.T) {
	store := NewHealthStore()
	status := store.Status()

	if status.UptimeSamples != 0 {
		t.Errorf("expected 0 samples, got %d", status.UptimeSamples)
	}
	if status.UptimePct != 0 {
		t.Errorf("expected 0%% uptime with no data, got %v", status.UptimePct)
	}
	if len(status.Services) != 0 {
		t.Errorf("expected no services, got %+v", status.Services)
	}
	for i, level := range status.UptimeDays {
		if level != LevelNoData {
			t.Errorf("expected day %d to be nodata, got %q", i, level)
		}
	}
}

func TestHealthStore_PrunesOutsideWindow(t *testing.T) {
	store := NewHealthStore()
	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	recent := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)

	store.Record([]ProbeResult{{Name: "Laravel API", Up: true, CheckedAt: old}}, old)
	store.Record([]ProbeResult{{Name: "Laravel API", Up: true, CheckedAt: recent}}, recent)

	status := store.Status()
	if status.UptimeSamples != 1 {
		t.Errorf("expected only the recent sample after pruning, got %d", status.UptimeSamples)
	}
	if status.UptimeDays[UptimeWindowDays-1] != LevelOK {
		t.Errorf("expected today to be ok, got %q", status.UptimeDays[UptimeWindowDays-1])
	}
}

func TestLevelForRatio(t *testing.T) {
	cases := map[float64]string{
		1.0:  LevelOK,
		0.99: LevelOK,
		0.95: LevelWarn,
		0.90: LevelWarn,
		0.5:  LevelBad,
		0.0:  LevelBad,
	}
	for ratio, want := range cases {
		if got := levelForRatio(ratio); got != want {
			t.Errorf("levelForRatio(%v): expected %q, got %q", ratio, want, got)
		}
	}
}
