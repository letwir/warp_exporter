@meta=text/POLYGLYPH/1
@target=warp_exporter
@lang=go1.22;deps=0(stdlib-only);bin=static-linux-amd64(~6.5MB);rss=~2MB

Σ=Prometheus/vmagent exporter for Cloudflare WARP (`warp-cli` + Linux TUN I/F + CF trace probe).
ARCH: bg-loop(`-interval`=15s)→Snapshot(RWMutex)→HTTP(`/metrics`,`/healthz`,<1ms scrape).

FILES:
- `go.mod`: module `warp-exporter`, go 1.22, 0 external deps.
- `main.go`: `Collector`{`warp-cli status`, `warp-cli tunnel stats`, `/sys/class/net/<iface>/statistics/*`, IPv4 HTTP GET `probeURL`}.
- `warp-exporter.service`: systemd unit → `/usr/local/bin/warp-exporter -listen :9197 -warp-cli /usr/bin/warp-cli -iface CloudflareWARP -interval 15s -probe-interval 30s`.
- `grafana/warp-dashboard.json`: Grafana v39 importable dashboard (`$datasource`, `$instance`; stat+timeseries panels).
- `examples/proxmox-lxc-systemd.md`: Proxmox LXC (`pct push`) + systemd + `vmagent` scrape deployment guide.
- `README.md` / `USAGE.md`: human docs & links.

FLAGS:
-listen=":9197" | -warp-cli="/usr/bin/warp-cli" | -iface="CloudflareWARP" | -interval=15s | -probe-url="https://www.cloudflare.com/cdn-cgi/trace"(empty=off) | -probe-interval=30s

METRICS:
- status: `warp_up`(0|1), `warp_network_healthy`(0|1), `warp_status_info{status,network}`=1
- tunnel: `warp_tunnel_info{endpoint}`=1, `warp_tunnel_handshake_age_seconds`, `warp_tunnel_{sent,received}_bytes_total`, `warp_tunnel_latency_seconds`, `warp_tunnel_loss_ratio`
- iface(`device=<iface>`): `warp_interface_{rx,tx}_bytes_total`, `warp_interface_{rx,tx}_bytes_per_second`, `warp_interface_{rx,tx}_{packets,errors,dropped}_total`
- probe(IPv4-only): `warp_probe_success`(0|1), `warp_probe_duration_seconds`, `warp_probe_{warp,gateway}_on`(0|1), `warp_probe_info{colo,loc,warp,gateway}`=1
- meta: `warp_exporter_collect_duration_seconds`

BUILD: `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-s -w" -o warp-exporter .`
DEPLOY: systemd(`/usr/local/bin/warp-exporter`, `/etc/systemd/system/warp-exporter.service`) | Proxmox LXC(`pct push <vmid>`).
SCRAPE(vmagent): `targets: ["<host>:9197"]`, `scrape_interval: 15s`.
PROMQL: `rate(warp_interface_rx_bytes_total[1m])*8`, `warp_probe_duration_seconds*1000`, `warp_up`.
