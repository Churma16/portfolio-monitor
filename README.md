# portfolio-monitor

Ultra-lightweight centralized telemetry & Prometheus metrics aggregator for `churma.codes`.

## Features
- **Zero-Dependency Core**: Standard Go library runtime (~10MB binary, ~8MB RAM).
- **Ingestion API**: `POST /api/events` (and `/api/metrics`) accepts single or batch telemetry events from portfolio backends.
- **Prometheus Exporter**: `GET /metrics` exposes standard Prometheus text exposition format (counters, histograms, summaries).
- **Health & Inspection**: `GET /health` and `GET /api/stats` for live JSON status and recent events inspection.
- **Uptime Probing**: `GET /api/status` exposes per-service up/down, a rolling 30-day uptime history, and aggregate uptime for the frontend status card.

## API Contracts

### Ingestion: `POST /api/events`
```json
{
  "source": "laravel",
  "type": "http_request",
  "endpoint": "/api/projects",
  "status_code": 200,
  "duration_ms": 14.5,
  "metadata": {
    "ip": "127.0.0.1"
  }
}
```

Response (`202 Accepted`):
```json
{
  "status": "recorded",
  "count": 1
}
```

### Health Status: `GET /api/status`
Public, CORS-open, read-only snapshot consumed by the frontend status card. The
monitor probes each configured target's `/health` on an interval and keeps a
rolling 30-day uptime window.

```json
{
  "checked_at": "2026-12-13T00:00:00Z",
  "uptime_pct": 99.98,
  "uptime_samples": 4320,
  "uptime_days": ["nodata", "ok", "ok", "warn", "ok"],
  "services": [
    { "name": "Laravel API", "up": true, "latency_ms": 42.1, "checked_at": "2026-12-13T00:00:00Z" },
    { "name": "Redis", "up": true, "latency_ms": 0, "checked_at": "2026-12-13T00:00:00Z" }
  ]
}
```

- `uptime_days` always has 30 entries (oldest → today): `ok`, `warn`, `bad`, or
  `nodata` (no probes recorded that day). `uptime_samples == 0` means no data yet.
- The `Redis` row is synthetic: it is `up` only when every probed backend that
  reports `redis_alive` in its `/health` body reports `true`.

#### Configuration
| Env var | Default | Description |
| --- | --- | --- |
| `MONITOR_HEALTH_TARGETS` | _(empty)_ | Comma-separated `name=url` health endpoints to probe, e.g. `Laravel API=https://api-laravel.churma.codes/api/health`. Empty disables probing. |
| `MONITOR_HEALTH_INTERVAL` | `30s` | Probe cadence (Go duration). |
| `MONITOR_HEALTH_TIMEOUT` | `5s` | Per-probe timeout (Go duration). |
