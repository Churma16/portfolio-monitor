package monitor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// maxProbeBody bounds how much of a health response body is read when parsing
// the optional redis_alive flag.
const maxProbeBody = 4 << 10

// Prober periodically probes a set of Targets and records the results into a
// HealthStore.
type Prober struct {
	store    *HealthStore
	targets  []Target
	client   *http.Client
	interval time.Duration
}

// NewProber builds a Prober. A non-positive timeout falls back to 5s and a
// non-positive interval falls back to 30s.
func NewProber(store *HealthStore, targets []Target, timeout, interval time.Duration) *Prober {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if interval <= 0 {
		interval = 30 * time.Second
	}
	return &Prober{
		store:    store,
		targets:  targets,
		client:   &http.Client{Timeout: timeout},
		interval: interval,
	}
}

// Run probes immediately, then on every interval tick until ctx is cancelled.
func (p *Prober) Run(ctx context.Context) {
	if len(p.targets) == 0 {
		return
	}

	p.ProbeOnce(ctx)

	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.ProbeOnce(ctx)
		}
	}
}

// ProbeOnce probes every target concurrently and records the batch.
func (p *Prober) ProbeOnce(ctx context.Context) {
	if len(p.targets) == 0 {
		return
	}

	results := make([]ProbeResult, len(p.targets))
	var wg sync.WaitGroup

	for i, target := range p.targets {
		wg.Add(1)
		go func(i int, target Target) {
			defer wg.Done()
			results[i] = p.probe(ctx, target)
		}(i, target)
	}

	wg.Wait()
	p.store.Record(results, time.Now().UTC())
}

// probe performs a single GET against target.URL and captures latency, the
// up/down outcome, and the optional redis_alive flag from the JSON body.
func (p *Prober) probe(ctx context.Context, target Target) ProbeResult {
	start := time.Now()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.URL, nil)
	if err != nil {
		return ProbeResult{Name: target.Name, Up: false, CheckedAt: time.Now().UTC()}
	}
	req.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(req)
	latency := float64(time.Since(start).Microseconds()) / 1000.0
	checkedAt := time.Now().UTC()
	if err != nil {
		return ProbeResult{Name: target.Name, Up: false, LatencyMs: latency, CheckedAt: checkedAt}
	}
	defer resp.Body.Close()

	up := resp.StatusCode >= 200 && resp.StatusCode < 300

	var redisAlive *bool
	if up {
		// An HTML 2xx means the request hit a catch-all (e.g. an SPA fallback)
		// rather than a real health endpoint. Treat it as down so a
		// misconfigured target cannot report a false "up".
		if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") {
			up = false
		} else {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxProbeBody))
			if readErr == nil {
				var payload struct {
					RedisAlive *bool `json:"redis_alive"`
				}
				if json.Unmarshal(body, &payload) == nil && payload.RedisAlive != nil {
					value := *payload.RedisAlive
					redisAlive = &value
				}
			}
		}
	}

	return ProbeResult{
		Name:       target.Name,
		Up:         up,
		LatencyMs:  latency,
		RedisAlive: redisAlive,
		CheckedAt:  checkedAt,
	}
}
