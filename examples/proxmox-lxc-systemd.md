# Proxmox LXC + systemd + vmagent Deployment Example

Example of deploying `warp_exporter` inside a Proxmox VE LXC container (e.g. VMID `110`, `pi-hole` running `warp-svc`) and scraping it from a separate Docker host running `vmagent`.

## 1. Build Static Linux Binary

```bash
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-s -w" -o warp-exporter-linux-amd64 .
```

## 2. Deploy to Proxmox LXC (`pct push`)

```bash
scp warp-exporter-linux-amd64 warp-exporter.service pm3:/tmp/

ssh pm3 "
  pct push 110 /tmp/warp-exporter-linux-amd64 /usr/local/bin/warp-exporter --perms 0755
  pct push 110 /tmp/warp-exporter.service /etc/systemd/system/warp-exporter.service --perms 0644
  rm -f /tmp/warp-exporter-linux-amd64 /tmp/warp-exporter.service
  pct exec 110 -- bash -c '
    systemctl daemon-reload
    systemctl enable --now warp-exporter.service
    systemctl is-active warp-exporter.service
    curl -s http://127.0.0.1:9197/metrics | head -n 30
  '
"
```

## 3. `vmagent` Scrape Configuration (on Docker host)

```yaml
- job_name: 'warp-exporter'
  scrape_interval: 15s
  static_configs:
    - targets: ['192.168.175.49:9197']
      labels:
        instance: 'pi-hole'
```

## 4. Import Grafana Dashboard

Import [`grafana/warp-dashboard.json`](../grafana/warp-dashboard.json) in Grafana (`Dashboards → Import`) and select your VictoriaMetrics / Prometheus datasource.
