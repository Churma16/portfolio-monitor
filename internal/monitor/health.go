package monitor

import (
	"math"
	"strings"
	"sync"
	"time"
)

// UptimeWindowDays is the number of trailing calendar days (UTC) kept for the
// uptime history and the length of the uptime_days array in the status payload.
const UptimeWindowDays = 30

// dayLayout is the calendar key format used for daily uptime buckets.
const dayLayout = "2006-01-02"

// Uptime level labels returned per day in StatusSummary.UptimeDays.
const (
	LevelOK     = "ok"
	LevelWarn   = "warn"
	LevelBad    = "bad"
	LevelNoData = "nodata"
)

// RedisServiceName is the synthetic service row aggregated from the
// redis_alive flag reported by probed backends.
const RedisServiceName = "Redis"

// Target is a single service the prober periodically checks.
type Target struct {
	Name string
	URL  string
}

// ProbeResult is the outcome of a single probe against a Target.
type ProbeResult struct {
	Name       string
	Up         bool
	LatencyMs  float64
	RedisAlive *bool
	CheckedAt  time.Time
}

// ServiceStatus is the current health snapshot for one service.
type ServiceStatus struct {
	Name      string    `json:"name"`
	Up        bool      `json:"up"`
	LatencyMs float64   `json:"latency_ms"`
	CheckedAt time.Time `json:"checked_at"`
}

// StatusSummary is the JSON payload served by GET /api/status.
type StatusSummary struct {
	CheckedAt     time.Time       `json:"checked_at"`
	UptimePct     float64         `json:"uptime_pct"`
	UptimeSamples uint64          `json:"uptime_samples"`
	UptimeDays    []string        `json:"uptime_days"`
	Services      []ServiceStatus `json:"services"`
}

// dayBucket accumulates probe outcomes for one calendar day (UTC).
type dayBucket struct {
	up    uint64
	total uint64
}

// HealthStore tracks the current status of probed services and a rolling
// window of daily uptime buckets. It is safe for concurrent use.
type HealthStore struct {
	mu        sync.RWMutex
	buckets   map[string]*dayBucket
	services  map[string]ServiceStatus
	order     []string
	redisSeen bool
	lastCheck time.Time
}

// NewHealthStore initializes an empty HealthStore.
func NewHealthStore() *HealthStore {
	return &HealthStore{
		buckets:  make(map[string]*dayBucket),
		services: make(map[string]ServiceStatus),
	}
}

// Record applies one batch of probe results at the given time. Backend probes
// feed the daily uptime buckets; the synthetic Redis row reflects whether every
// backend that reported redis_alive said it was up.
func (s *HealthStore) Record(results []ProbeResult, now time.Time) {
	now = now.UTC()
	dayKey := now.Format(dayLayout)

	s.mu.Lock()
	defer s.mu.Unlock()

	bucket := s.buckets[dayKey]
	if bucket == nil {
		bucket = &dayBucket{}
		s.buckets[dayKey] = bucket
	}

	redisReported := false
	redisAllUp := true

	for _, r := range results {
		bucket.total++
		if r.Up {
			bucket.up++
		}

		s.setServiceLocked(ServiceStatus{
			Name:      r.Name,
			Up:        r.Up,
			LatencyMs: round2(r.LatencyMs),
			CheckedAt: r.CheckedAt,
		})

		if r.RedisAlive != nil {
			redisReported = true
			if !*r.RedisAlive {
				redisAllUp = false
			}
		}
	}

	// The Redis row appears once any backend has reported redis_alive. Once it
	// is known, keep it current: if this batch has no redis_alive signal (e.g.
	// every backend is down) it is reported down rather than left stale-up.
	if redisReported {
		s.redisSeen = true
	}
	if s.redisSeen && len(results) > 0 {
		s.setServiceLocked(ServiceStatus{
			Name:      RedisServiceName,
			Up:        redisReported && redisAllUp,
			LatencyMs: 0,
			CheckedAt: now,
		})
	}

	s.lastCheck = now
	s.pruneLocked(now)
}

// setServiceLocked upserts a service snapshot, preserving first-seen order.
func (s *HealthStore) setServiceLocked(status ServiceStatus) {
	if _, ok := s.services[status.Name]; !ok {
		s.order = append(s.order, status.Name)
	}
	s.services[status.Name] = status
}

// pruneLocked drops daily buckets older than the uptime window.
func (s *HealthStore) pruneLocked(now time.Time) {
	cutoff := now.AddDate(0, 0, -(UptimeWindowDays - 1)).Format(dayLayout)
	for key := range s.buckets {
		if key < cutoff {
			delete(s.buckets, key)
		}
	}
}

// Status returns a thread-safe snapshot for the status endpoint.
func (s *HealthStore) Status() StatusSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()

	reference := s.lastCheck
	if reference.IsZero() {
		reference = time.Now().UTC()
	}

	days := make([]string, UptimeWindowDays)
	var up, total uint64

	for i := 0; i < UptimeWindowDays; i++ {
		offset := -(UptimeWindowDays - 1 - i)
		key := reference.AddDate(0, 0, offset).Format(dayLayout)

		bucket := s.buckets[key]
		if bucket == nil || bucket.total == 0 {
			days[i] = LevelNoData
			continue
		}

		days[i] = levelForRatio(float64(bucket.up) / float64(bucket.total))
		up += bucket.up
		total += bucket.total
	}

	pct := 0.0
	if total > 0 {
		pct = round2(float64(up) / float64(total) * 100)
	}

	services := make([]ServiceStatus, 0, len(s.order))
	for _, name := range s.order {
		if svc, ok := s.services[name]; ok {
			services = append(services, svc)
		}
	}

	return StatusSummary{
		CheckedAt:     s.lastCheck,
		UptimePct:     pct,
		UptimeSamples: total,
		UptimeDays:    days,
		Services:      services,
	}
}

// levelForRatio maps a day's success ratio to an uptime level label.
func levelForRatio(ratio float64) string {
	switch {
	case ratio >= 0.99:
		return LevelOK
	case ratio >= 0.90:
		return LevelWarn
	default:
		return LevelBad
	}
}

// round2 rounds a float to two decimal places.
func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

// ParseTargets parses a comma-separated "name=url" list into Targets. Entries
// without a URL are skipped; an entry without a name falls back to its URL.
func ParseTargets(raw string) []Target {
	parts := strings.Split(raw, ",")
	targets := make([]Target, 0, len(parts))

	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		name, url, found := strings.Cut(part, "=")
		name = strings.TrimSpace(name)
		url = strings.TrimSpace(url)
		if !found {
			url = name
			name = ""
		}
		if url == "" {
			continue
		}
		if name == "" {
			name = url
		}

		targets = append(targets, Target{Name: name, URL: url})
	}

	return targets
}
