# warp_exporter

Lightweight, zero-dependency Go Prometheus exporter for **Cloudflare WARP (`warp-cli`)** designed for `vmagent` / VictoriaMetrics / Prometheus + Grafana.

## Features

- **Zero external dependencies**: Pure Go standard library, single static binary (~6.5 MB).
- **Non-blocking scrapes**: Collects metrics in a background loop (`-interval`, default `15s`) so `/metrics` responds in `< 1ms`.
- **Comprehensive WARP observability**:
  - `warp-cli --accept-tos status` (connection & network health)
  - `warp-cli --accept-tos tunnel stats` (endpoint, handshake age, sent/received bytes, latency, packet loss)
  - `/sys/class/net/CloudflareWARP/statistics/*` (RX/TX bytes, packets, errors, drops, and instantaneous bytes/sec throughput)
  - Optional IPv4 Cloudflare edge trace probe (`https://www.cloudflare.com/cdn-cgi/trace`) for HTTP RTT, `colo`, `warp=on`, and `gateway=on`

## Quick Start

```bash
# Build static Linux amd64 binary
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-s -w" -o warp-exporter .

# Run
./warp-exporter -listen :9197
```

See [USAGE.md](USAGE.md) for systemd installation, `vmagent` scrape configuration, and Grafana PromQL/MetricsQL queries.  
For LLM/agent consumption, see [README-forLLM.md](README-forLLM.md).
