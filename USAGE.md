# Usage Guide

## 1. Build

```bash
# Linux amd64 (static)
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-s -w" -o warp-exporter .
```

## 2. CLI Flags

| Flag | Default | Description |
|---|---|---|
| `-listen` | `:9197` | HTTP listen address (`/metrics`, `/healthz`) |
| `-warp-cli` | `/usr/bin/warp-cli` | Path to `warp-cli` binary |
| `-iface` | `CloudflareWARP` | Linux network interface name |
| `-interval` | `15s` | Background collection interval for `warp-cli` and interface stats |
| `-probe-url` | `https://www.cloudflare.com/cdn-cgi/trace` | Cloudflare trace URL for IPv4 RTT/WARP probe (set `""` to disable) |
| `-probe-interval` | `30s` | Interval for Cloudflare trace probe |

## 3. Deploy with systemd

```bash
sudo install -m 0755 warp-exporter /usr/local/bin/warp-exporter
sudo install -m 0644 warp-exporter.service /etc/systemd/system/warp-exporter.service
sudo systemctl daemon-reload
sudo systemctl enable --now warp-exporter.service
curl -s http://127.0.0.1:9197/metrics
```

For deploying inside a Proxmox VE LXC container (`pct push`) and scraping from a separate Docker host, see [examples/proxmox-lxc-systemd.md](examples/proxmox-lxc-systemd.md).

## 4. `vmagent` Scrape Config

Add the following job to your `vmagent` `scrape.yml` / `prometheus.yml`:

```yaml
- job_name: 'warp-exporter'
  scrape_interval: 15s
  static_configs:
    - targets: ['<HOST_IP>:9197']
      labels:
        instance: 'pi-hole'
```

## 5. Grafana Dashboard & Queries

Import [grafana/warp-dashboard.json](grafana/warp-dashboard.json) directly in Grafana (`Dashboards → Import`), or use these MetricsQL / PromQL queries:

- **Download / Upload Speed (bps)**:
  ```promql
  rate(warp_interface_rx_bytes_total[1m]) * 8
  rate(warp_interface_tx_bytes_total[1m]) * 8
  ```
- **WARP Connection Status**:
  ```promql
  warp_up
  warp_network_healthy
  ```
- **Cloudflare Edge RTT (ms)**:
  ```promql
  warp_probe_duration_seconds * 1000
  ```
- **WARP / Gateway Active Check**:
  ```promql
  warp_probe_warp_on
  warp_probe_gateway_on
  ```
