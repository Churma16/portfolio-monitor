package monitor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestProber_ProbeOnceRecordsResults(t *testing.T) {
	upServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"UP","redis_alive":true,"redis_processing_time":0.5}`))
	}))
	defer upServer.Close()

	redisDownServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"UP","redis_alive":false}`))
	}))
	defer redisDownServer.Close()

	downServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer downServer.Close()

	targets := []Target{
		{Name: "Laravel API", URL: upServer.URL},
		{Name: "Go API", URL: redisDownServer.URL},
		{Name: "Express API", URL: downServer.URL},
	}

	store := NewHealthStore()
	prober := NewProber(store, targets, time.Second, time.Minute)
	prober.ProbeOnce(context.Background())

	status := store.Status()
	if status.UptimeSamples != 3 {
		t.Fatalf("expected 3 samples, got %d", status.UptimeSamples)
	}

	byName := make(map[string]ServiceStatus, len(status.Services))
	for _, svc := range status.Services {
		byName[svc.Name] = svc
	}

	if !byName["Laravel API"].Up {
		t.Error("expected Laravel API up")
	}
	if !byName["Go API"].Up {
		t.Error("expected Go API up")
	}
	if byName["Express API"].Up {
		t.Error("expected Express API down on 500")
	}
	if redis, ok := byName[RedisServiceName]; !ok || redis.Up {
		t.Errorf("expected Redis down when a backend reports redis_alive=false, got %+v", byName[RedisServiceName])
	}
}

func TestProber_ProbeOnceEmptyTargetsIsNoop(t *testing.T) {
	store := NewHealthStore()
	prober := NewProber(store, nil, time.Second, time.Minute)
	prober.ProbeOnce(context.Background())

	if status := store.Status(); status.UptimeSamples != 0 {
		t.Errorf("expected no samples for empty targets, got %d", status.UptimeSamples)
	}
}

func TestProber_HTMLFallbackCountsAsDown(t *testing.T) {
	spaFallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<!DOCTYPE html><html><body>app</body></html>"))
	}))
	defer spaFallback.Close()

	store := NewHealthStore()
	prober := NewProber(store, []Target{{Name: "Laravel API", URL: spaFallback.URL}}, time.Second, time.Minute)
	prober.ProbeOnce(context.Background())

	status := store.Status()
	if len(status.Services) != 1 {
		t.Fatalf("expected 1 service, got %d", len(status.Services))
	}
	if status.Services[0].Up {
		t.Error("expected an HTML 200 fallback to be reported down")
	}
}
