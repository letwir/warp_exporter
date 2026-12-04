package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Snapshot struct {
	UpdatedAt time.Time

	// warp-cli status
	StatusText     string
	NetworkText    string
	Connected      float64
	NetworkHealthy float64

	// warp-cli tunnel stats
	Endpoint         string
	HandshakeAgeSec  float64
	HasHandshakeAge  bool
	TunnelSentBytes  float64
	HasTunnelSent    bool
	TunnelRecvBytes  float64
	HasTunnelRecv    bool
	TunnelLatencySec float64
	HasTunnelLatency bool
	TunnelLossRatio  float64
	HasTunnelLoss    bool

	// /sys/class/net/<iface>/statistics
	IfacePresent bool
	RxBytes      uint64
	TxBytes      uint64
	RxPackets    uint64
	TxPackets    uint64
	RxErrors     uint64
	TxErrors     uint64
	RxDropped    uint64
	TxDropped    uint64
	RxBps        float64
	TxBps        float64

	// Cloudflare trace probe
	ProbeSuccess  float64
	ProbeDuration float64
	ProbeWarpOn   float64
	ProbeGwOn     float64
	ProbeColo     string
	ProbeLoc      string
	ProbeWarpStr  string
	ProbeGwStr    string

	CollectDuration float64
}

type Collector struct {
	mu            sync.RWMutex
	snap          Snapshot
	warpBin       string
	iface         string
	probeURL      string
	probeInterval time.Duration
	lastProbe     time.Time

	prevRx   uint64
	prevTx   uint64
	prevTime time.Time
	hasPrev  bool

	httpClient *http.Client
}

func NewCollector(warpBin, iface, probeURL string, probeInterval time.Duration) *Collector {
	dialer := &net.Dialer{Timeout: 4 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp4", addr)
		},
	}
	return &Collector{
		warpBin:       warpBin,
		iface:         iface,
		probeURL:      probeURL,
		probeInterval: probeInterval,
		httpClient: &http.Client{
			Timeout:   6 * time.Second,
			Transport: tr,
		},
	}
}

func (c *Collector) CollectOnce(ctx context.Context) {
	start := time.Now()
	c.mu.RLock()
	next := c.snap
	c.mu.RUnlock()

	next.UpdatedAt = start

	// 1. warp-cli status
	if out, err := runCmd(ctx, 4*time.Second, c.warpBin, "--accept-tos", "status"); err == nil {
		parseStatus(out, &next)
	} else {
		next.Connected = 0
		next.NetworkHealthy = 0
		next.StatusText = "error"
		next.NetworkText = "unknown"
	}

	// 2. warp-cli tunnel stats
	if out, err := runCmd(ctx, 4*time.Second, c.warpBin, "--accept-tos", "tunnel", "stats"); err == nil {
		parseTunnelStats(out, &next)
	}

	// 3. Linux interface statistics
	c.collectInterface(&next, start)

	// 4. Cloudflare trace probe (throttled by probeInterval)
	if c.probeURL != "" && (c.lastProbe.IsZero() || time.Since(c.lastProbe) >= c.probeInterval) {
		c.collectProbe(ctx, &next)
		c.lastProbe = time.Now()
	}

	next.CollectDuration = time.Since(start).Seconds()

	c.mu.Lock()
	c.snap = next
	c.mu.Unlock()
}

func runCmd(parent context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func parseStatus(out string, s *Snapshot) {
	s.Connected = 0
	s.NetworkHealthy = 0
	s.StatusText = "unknown"
	s.NetworkText = "unknown"

	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "status update:") {
			val := strings.TrimSpace(line[len("Status update:"):])
			s.StatusText = val
			if strings.EqualFold(val, "connected") {
				s.Connected = 1
			}
		} else if strings.HasPrefix(lower, "network:") {
			val := strings.TrimSpace(line[len("Network:"):])
			s.NetworkText = val
			if strings.EqualFold(val, "healthy") {
				s.NetworkHealthy = 1
			}
		}
	}
}

var (
	reBytes   = regexp.MustCompile(`(?i)([0-9]+(?:\.[0-9]+)?)\s*(b|kb|kib|mb|mib|gb|gib|tb|tib)\b`)
	reLatency = regexp.MustCompile(`(?i)([0-9]+(?:\.[0-9]+)?)\s*(ms|s|µs|us)\b`)
	rePercent = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*%`)
	reDurPart = regexp.MustCompile(`(?i)([0-9]+(?:\.[0-9]+)?)\s*(d|h|m|s|ms)\b`)
)

func parseTunnelStats(out string, s *Snapshot) {
	s.HasHandshakeAge = false
	s.HasTunnelSent = false
	s.HasTunnelRecv = false
	s.HasTunnelLatency = false
	s.HasTunnelLoss = false

	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(parts[0]))
		val := strings.TrimSpace(parts[1])

		switch {
		case strings.Contains(key, "endpoint"):
			s.Endpoint = val
		case strings.Contains(key, "handshake"):
			if sec, ok := parseDurationSec(val); ok {
				s.HandshakeAgeSec = sec
				s.HasHandshakeAge = true
			}
		case strings.Contains(key, "sent"):
			if b, ok := parseSizeBytes(val); ok {
				s.TunnelSentBytes = b
				s.HasTunnelSent = true
			}
		case strings.Contains(key, "received") || strings.Contains(key, "recv"):
			if b, ok := parseSizeBytes(val); ok {
				s.TunnelRecvBytes = b
				s.HasTunnelRecv = true
			}
		case strings.Contains(key, "latency") || strings.Contains(key, "rtt"):
			if sec, ok := parseLatencySec(val); ok {
				s.TunnelLatencySec = sec
				s.HasTunnelLatency = true
			}
		case strings.Contains(key, "loss"):
			if m := rePercent.FindStringSubmatch(val); len(m) == 2 {
				if v, err := strconv.ParseFloat(m[1], 64); err == nil {
					s.TunnelLossRatio = v / 100.0
					s.HasTunnelLoss = true
				}
			}
		}
	}
}

func parseSizeBytes(val string) (float64, bool) {
	m := reBytes.FindStringSubmatch(val)
	if len(m) != 3 {
		return 0, false
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	switch strings.ToLower(m[2]) {
	case "b":
		return v, true
	case "kb":
		return v * 1e3, true
	case "kib":
		return v * 1024, true
	case "mb":
		return v * 1e6, true
	case "mib":
		return v * 1024 * 1024, true
	case "gb":
		return v * 1e9, true
	case "gib":
		return v * 1024 * 1024 * 1024, true
	case "tb":
		return v * 1e12, true
	case "tib":
		return v * 1024 * 1024 * 1024 * 1024, true
	}
	return 0, false
}

func parseLatencySec(val string) (float64, bool) {
	m := reLatency.FindStringSubmatch(val)
	if len(m) != 3 {
		return 0, false
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	switch strings.ToLower(m[2]) {
	case "s":
		return v, true
	case "ms":
		return v / 1e3, true
	case "us", "µs":
		return v / 1e6, true
	}
	return 0, false
}

func parseDurationSec(val string) (float64, bool) {
	matches := reDurPart.FindAllStringSubmatch(val, -1)
	if len(matches) == 0 {
		return 0, false
	}
	var total float64
	for _, m := range matches {
		v, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			continue
		}
		switch strings.ToLower(m[2]) {
		case "d":
			total += v * 86400
		case "h":
			total += v * 3600
		case "m":
			total += v * 60
		case "s":
			total += v
		case "ms":
			total += v / 1e3
		}
	}
	return total, true
}

func readUintFile(path string) (uint64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func (c *Collector) collectInterface(s *Snapshot, now time.Time) {
	base := filepath.Join("/sys/class/net", c.iface, "statistics")
	rx, okRx := readUintFile(filepath.Join(base, "rx_bytes"))
	tx, okTx := readUintFile(filepath.Join(base, "tx_bytes"))
	if !okRx || !okTx {
		s.IfacePresent = false
		return
	}
	s.IfacePresent = true
	s.RxBytes = rx
	s.TxBytes = tx
	s.RxPackets, _ = readUintFile(filepath.Join(base, "rx_packets"))
	s.TxPackets, _ = readUintFile(filepath.Join(base, "tx_packets"))
	s.RxErrors, _ = readUintFile(filepath.Join(base, "rx_errors"))
	s.TxErrors, _ = readUintFile(filepath.Join(base, "tx_errors"))
	s.RxDropped, _ = readUintFile(filepath.Join(base, "rx_dropped"))
	s.TxDropped, _ = readUintFile(filepath.Join(base, "tx_dropped"))

	if c.hasPrev {
		dt := now.Sub(c.prevTime).Seconds()
		if dt > 0 {
			if rx >= c.prevRx {
				s.RxBps = float64(rx-c.prevRx) / dt
			}
			if tx >= c.prevTx {
				s.TxBps = float64(tx-c.prevTx) / dt
			}
		}
	}
	c.prevRx = rx
	c.prevTx = tx
	c.prevTime = now
	c.hasPrev = true
}

func (c *Collector) collectProbe(ctx context.Context, s *Snapshot) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.probeURL, nil)
	if err != nil {
		s.ProbeSuccess = 0
		return
	}
	start := time.Now()
	resp, err := c.httpClient.Do(req)
	elapsed := time.Since(start).Seconds()
	s.ProbeDuration = elapsed
	if err != nil {
		s.ProbeSuccess = 0
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if err != nil || resp.StatusCode != http.StatusOK {
		s.ProbeSuccess = 0
		return
	}
	s.ProbeSuccess = 1
	s.ProbeWarpOn = 0
	s.ProbeGwOn = 0
	sc := bufio.NewScanner(strings.NewReader(string(body)))
	for sc.Scan() {
		kv := strings.SplitN(strings.TrimSpace(sc.Text()), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch kv[0] {
		case "colo":
			s.ProbeColo = kv[1]
		case "loc":
			s.ProbeLoc = kv[1]
		case "warp":
			s.ProbeWarpStr = kv[1]
			if kv[1] == "on" || kv[1] == "plus" {
				s.ProbeWarpOn = 1
			}
		case "gateway":
			s.ProbeGwStr = kv[1]
			if kv[1] == "on" {
				s.ProbeGwOn = 1
			}
		}
	}
}

func escLabel(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, `"`, `\"`)
	v = strings.ReplaceAll(v, "\n", `\n`)
	return v
}

func (c *Collector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.RLock()
	s := c.snap
	c.mu.RUnlock()

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")

	fmt.Fprintf(w, "# HELP warp_up Whether Cloudflare WARP is connected (1=connected, 0=disconnected).\n")
	fmt.Fprintf(w, "# TYPE warp_up gauge\n")
	fmt.Fprintf(w, "warp_up %.0f\n", s.Connected)

	fmt.Fprintf(w, "# HELP warp_network_healthy Whether Cloudflare WARP reports network healthy (1=healthy, 0=otherwise).\n")
	fmt.Fprintf(w, "# TYPE warp_network_healthy gauge\n")
	fmt.Fprintf(w, "warp_network_healthy %.0f\n", s.NetworkHealthy)

	fmt.Fprintf(w, "# HELP warp_status_info Current WARP status labels.\n")
	fmt.Fprintf(w, "# TYPE warp_status_info gauge\n")
	fmt.Fprintf(w, "warp_status_info{status=%q,network=%q} 1\n", escLabel(s.StatusText), escLabel(s.NetworkText))

	if s.Endpoint != "" {
		fmt.Fprintf(w, "# HELP warp_tunnel_info Current WARP tunnel endpoint.\n")
		fmt.Fprintf(w, "# TYPE warp_tunnel_info gauge\n")
		fmt.Fprintf(w, "warp_tunnel_info{endpoint=%q} 1\n", escLabel(s.Endpoint))
	}
	if s.HasHandshakeAge {
		fmt.Fprintf(w, "# HELP warp_tunnel_handshake_age_seconds Seconds since last tunnel handshake.\n")
		fmt.Fprintf(w, "# TYPE warp_tunnel_handshake_age_seconds gauge\n")
		fmt.Fprintf(w, "warp_tunnel_handshake_age_seconds %.3f\n", s.HandshakeAgeSec)
	}
	if s.HasTunnelSent {
		fmt.Fprintf(w, "# HELP warp_tunnel_sent_bytes_total Bytes sent reported by warp-cli tunnel stats.\n")
		fmt.Fprintf(w, "# TYPE warp_tunnel_sent_bytes_total counter\n")
		fmt.Fprintf(w, "warp_tunnel_sent_bytes_total %.0f\n", s.TunnelSentBytes)
	}
	if s.HasTunnelRecv {
		fmt.Fprintf(w, "# HELP warp_tunnel_received_bytes_total Bytes received reported by warp-cli tunnel stats.\n")
		fmt.Fprintf(w, "# TYPE warp_tunnel_received_bytes_total counter\n")
		fmt.Fprintf(w, "warp_tunnel_received_bytes_total %.0f\n", s.TunnelRecvBytes)
	}
	if s.HasTunnelLatency {
		fmt.Fprintf(w, "# HELP warp_tunnel_latency_seconds Estimated tunnel latency reported by warp-cli.\n")
		fmt.Fprintf(w, "# TYPE warp_tunnel_latency_seconds gauge\n")
		fmt.Fprintf(w, "warp_tunnel_latency_seconds %.6f\n", s.TunnelLatencySec)
	}
	if s.HasTunnelLoss {
		fmt.Fprintf(w, "# HELP warp_tunnel_loss_ratio Estimated packet loss ratio (0..1) reported by warp-cli.\n")
		fmt.Fprintf(w, "# TYPE warp_tunnel_loss_ratio gauge\n")
		fmt.Fprintf(w, "warp_tunnel_loss_ratio %.6f\n", s.TunnelLossRatio)
	}

	if s.IfacePresent {
		iface := escLabel(c.iface)
		fmt.Fprintf(w, "# HELP warp_interface_rx_bytes_total Total received bytes on WARP interface.\n")
		fmt.Fprintf(w, "# TYPE warp_interface_rx_bytes_total counter\n")
		fmt.Fprintf(w, "warp_interface_rx_bytes_total{device=%q} %d\n", iface, s.RxBytes)

		fmt.Fprintf(w, "# HELP warp_interface_tx_bytes_total Total transmitted bytes on WARP interface.\n")
		fmt.Fprintf(w, "# TYPE warp_interface_tx_bytes_total counter\n")
		fmt.Fprintf(w, "warp_interface_tx_bytes_total{device=%q} %d\n", iface, s.TxBytes)

		fmt.Fprintf(w, "# HELP warp_interface_rx_bytes_per_second Current receive throughput in bytes/sec on WARP interface.\n")
		fmt.Fprintf(w, "# TYPE warp_interface_rx_bytes_per_second gauge\n")
		fmt.Fprintf(w, "warp_interface_rx_bytes_per_second{device=%q} %.2f\n", iface, s.RxBps)

		fmt.Fprintf(w, "# HELP warp_interface_tx_bytes_per_second Current transmit throughput in bytes/sec on WARP interface.\n")
		fmt.Fprintf(w, "# TYPE warp_interface_tx_bytes_per_second gauge\n")
		fmt.Fprintf(w, "warp_interface_tx_bytes_per_second{device=%q} %.2f\n", iface, s.TxBps)

		fmt.Fprintf(w, "# HELP warp_interface_rx_packets_total Total received packets on WARP interface.\n")
		fmt.Fprintf(w, "# TYPE warp_interface_rx_packets_total counter\n")
		fmt.Fprintf(w, "warp_interface_rx_packets_total{device=%q} %d\n", iface, s.RxPackets)

		fmt.Fprintf(w, "# HELP warp_interface_tx_packets_total Total transmitted packets on WARP interface.\n")
		fmt.Fprintf(w, "# TYPE warp_interface_tx_packets_total counter\n")
		fmt.Fprintf(w, "warp_interface_tx_packets_total{device=%q} %d\n", iface, s.TxPackets)

		fmt.Fprintf(w, "# HELP warp_interface_rx_errors_total Total receive errors on WARP interface.\n")
		fmt.Fprintf(w, "# TYPE warp_interface_rx_errors_total counter\n")
		fmt.Fprintf(w, "warp_interface_rx_errors_total{device=%q} %d\n", iface, s.RxErrors)

		fmt.Fprintf(w, "# HELP warp_interface_tx_errors_total Total transmit errors on WARP interface.\n")
		fmt.Fprintf(w, "# TYPE warp_interface_tx_errors_total counter\n")
		fmt.Fprintf(w, "warp_interface_tx_errors_total{device=%q} %d\n", iface, s.TxErrors)

		fmt.Fprintf(w, "# HELP warp_interface_rx_dropped_total Total dropped receive packets on WARP interface.\n")
		fmt.Fprintf(w, "# TYPE warp_interface_rx_dropped_total counter\n")
		fmt.Fprintf(w, "warp_interface_rx_dropped_total{device=%q} %d\n", iface, s.RxDropped)

		fmt.Fprintf(w, "# HELP warp_interface_tx_dropped_total Total dropped transmit packets on WARP interface.\n")
		fmt.Fprintf(w, "# TYPE warp_interface_tx_dropped_total counter\n")
		fmt.Fprintf(w, "warp_interface_tx_dropped_total{device=%q} %d\n", iface, s.TxDropped)
	}

	if c.probeURL != "" {
		fmt.Fprintf(w, "# HELP warp_probe_success Whether Cloudflare trace probe succeeded (1=ok, 0=fail).\n")
		fmt.Fprintf(w, "# TYPE warp_probe_success gauge\n")
		fmt.Fprintf(w, "warp_probe_success %.0f\n", s.ProbeSuccess)

		fmt.Fprintf(w, "# HELP warp_probe_duration_seconds HTTP RTT to Cloudflare edge trace endpoint.\n")
		fmt.Fprintf(w, "# TYPE warp_probe_duration_seconds gauge\n")
		fmt.Fprintf(w, "warp_probe_duration_seconds %.6f\n", s.ProbeDuration)

		fmt.Fprintf(w, "# HELP warp_probe_warp_on Whether Cloudflare trace reports warp=on/plus.\n")
		fmt.Fprintf(w, "# TYPE warp_probe_warp_on gauge\n")
		fmt.Fprintf(w, "warp_probe_warp_on %.0f\n", s.ProbeWarpOn)

		fmt.Fprintf(w, "# HELP warp_probe_gateway_on Whether Cloudflare trace reports gateway=on.\n")
		fmt.Fprintf(w, "# TYPE warp_probe_gateway_on gauge\n")
		fmt.Fprintf(w, "warp_probe_gateway_on %.0f\n", s.ProbeGwOn)

		if s.ProbeColo != "" {
			fmt.Fprintf(w, "# HELP warp_probe_info Cloudflare edge trace metadata.\n")
			fmt.Fprintf(w, "# TYPE warp_probe_info gauge\n")
			fmt.Fprintf(w, "warp_probe_info{colo=%q,loc=%q,warp=%q,gateway=%q} 1\n",
				escLabel(s.ProbeColo), escLabel(s.ProbeLoc), escLabel(s.ProbeWarpStr), escLabel(s.ProbeGwStr))
		}
	}

	fmt.Fprintf(w, "# HELP warp_exporter_collect_duration_seconds Duration of last background collection.\n")
	fmt.Fprintf(w, "# TYPE warp_exporter_collect_duration_seconds gauge\n")
	fmt.Fprintf(w, "warp_exporter_collect_duration_seconds %.6f\n", s.CollectDuration)
}

func main() {
	listen := flag.String("listen", ":9197", "HTTP listen address")
	warpBin := flag.String("warp-cli", "/usr/bin/warp-cli", "Path to warp-cli binary")
	iface := flag.String("iface", "CloudflareWARP", "WARP network interface name")
	interval := flag.Duration("interval", 15*time.Second, "Collection interval for warp-cli and interface stats")
	probeURL := flag.String("probe-url", "https://www.cloudflare.com/cdn-cgi/trace", "Cloudflare trace URL for RTT/WARP probe (empty to disable)")
	probeInterval := flag.Duration("probe-interval", 30*time.Second, "Interval for Cloudflare trace probe")
	flag.Parse()

	collector := NewCollector(*warpBin, *iface, *probeURL, *probeInterval)
	collector.CollectOnce(context.Background())

	go func() {
		ticker := time.NewTicker(*interval)
		defer ticker.Stop()
		for range ticker.C {
			collector.CollectOnce(context.Background())
		}
	}()

	mux := http.NewServeMux()
	mux.Handle("/metrics", collector)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})

	log.Printf("warp-exporter listening on %s (iface=%s, interval=%s, probe=%s)", *listen, *iface, *interval, *probeInterval)
	if err := http.ListenAndServe(*listen, mux); err != nil {
		log.Fatal(err)
	}
}
