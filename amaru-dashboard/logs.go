package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	logTailMax     = 256 * 1024
	recentLogMax   = 12
	recentLogChars = 240
)

type observedPeer struct {
	IP        string
	Port      int
	Direction string
	SeenAt    time.Time
}

type logTailer struct {
	path string

	mu          sync.Mutex
	lastTip     tipInfo
	inCount     *int64
	outCount    *int64
	recentLines []string
	offset      int64
	livePeers   map[string]observedPeer
}

func newLogTailer(path string) *logTailer {
	return &logTailer{path: path, livePeers: make(map[string]observedPeer)}
}

func (t *logTailer) loop(ctx context.Context) {
	t.scan(true)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			t.scan(false)
		}
	}
}

func (t *logTailer) tip() tipInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	tip := t.lastTip
	if tip.Slot == nil && tip.Height == nil {
		tip.Unavailable = true
		if tip.UnavailReason == "" {
			tip.UnavailReason = "No tip.adopt (or equivalent) line has been observed in Amaru JSON logs yet."
		}
		tip.Source = "none"
		return tip
	}
	if tip.ObservedAt != "" {
		if ts, err := time.Parse(time.RFC3339Nano, tip.ObservedAt); err == nil {
			age := int64(time.Since(ts).Seconds())
			if age < 0 {
				age = 0
			}
			tip.AgeSeconds = &age
		} else if ts, err := time.Parse(time.RFC3339, tip.ObservedAt); err == nil {
			age := int64(time.Since(ts).Seconds())
			if age < 0 {
				age = 0
			}
			tip.AgeSeconds = &age
		}
	}
	return tip
}

func (t *logTailer) inbound() *int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.inCount
}

func (t *logTailer) outbound() *int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.outCount
}

func (t *logTailer) recent() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]string, len(t.recentLines))
	copy(out, t.recentLines)
	return out
}

func (t *logTailer) peers() []observedPeer {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]observedPeer, 0, len(t.livePeers))
	for _, p := range t.livePeers {
		out = append(out, p)
	}
	return out
}

func (t *logTailer) scan(fromEnd bool) {
	f, err := os.Open(t.path)
	if err != nil {
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return
	}
	size := st.Size()

	t.mu.Lock()
	start := t.offset
	t.mu.Unlock()

	if fromEnd || start > size {
		start = size - logTailMax
		if start < 0 {
			start = 0
		}
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return
	}
	br := bufio.NewReaderSize(f, 32*1024)
	if start > 0 {
		// Drop a possible partial first line.
		_, _ = br.ReadBytes('\n')
	}
	var consumed int64
	for {
		line, err := br.ReadBytes('\n')
		consumed += int64(len(line))
		if len(bytes.TrimSpace(line)) > 0 {
			t.ingestLine(string(bytes.TrimSpace(line)))
		}
		if err != nil {
			break
		}
	}
	t.mu.Lock()
	t.offset = start + consumed
	if t.offset > size {
		t.offset = size
	}
	t.mu.Unlock()
}

func (t *logTailer) ingestLine(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	t.mu.Lock()
	t.recentLines = append(t.recentLines, trimLog(line))
	if len(t.recentLines) > recentLogMax {
		t.recentLines = t.recentLines[len(t.recentLines)-recentLogMax:]
	}
	t.mu.Unlock()

	if !strings.HasPrefix(line, "{") {
		t.ingestTextTip(line)
		return
	}
	var raw any
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		t.ingestTextTip(line)
		return
	}
	flat := map[string]any{}
	flattenJSON("", raw, flat)

	ts := firstString(flat, "timestamp", "time", "ts")
	target := firstString(flat, "target", "span.name")
	msg := firstString(flat, "fields.message", "message", "span.name")
	kind := firstString(flat, "adopt_kind", "fields.adopt_kind")

	slot := firstInt(flat, "slot", "fields.slot", "span.slot")
	height := firstInt(flat, "block_height", "fields.block_height", "height", "fields.height", "blockNum")
	epoch := firstInt(flat, "epoch", "fields.epoch")

	looksLikeTip := strings.Contains(strings.ToLower(msg), "tip.adopt") ||
		strings.Contains(strings.ToLower(target), "blockperf") ||
		(slot != nil && height != nil)

	if looksLikeTip && (slot != nil || height != nil) {
		tip := tipInfo{
			Slot:       slot,
			Height:     height,
			Epoch:      epoch,
			AdoptKind:  kind,
			ObservedAt: normalizeTime(ts),
			Source:     "amaru.ndjson",
			Message:    msg,
			LogTarget:  target,
		}
		t.mu.Lock()
		t.lastTip = tip
		t.mu.Unlock()
	}

	if v := firstInt(flat, "inbound", "fields.inbound", "inboundConns", "connectionManager_inboundConns_int"); v != nil {
		t.mu.Lock()
		t.inCount = v
		t.mu.Unlock()
	}
	if v := firstInt(flat, "outbound", "fields.outbound", "outboundConns", "connectionManager_outboundConns_int"); v != nil {
		t.mu.Lock()
		t.outCount = v
		t.mu.Unlock()
	}

	t.ingestPeerEvent(strings.ToLower(msg+" "+target), flat, line)
}

func (t *logTailer) ingestPeerEvent(hay string, flat map[string]any, rawLine string) {
	kind := classifyPeerLog(hay)
	if kind == peerLogIgnore {
		return
	}
	addr := firstString(flat, "peer", "fields.peer", "remote", "fields.remote", "addr", "fields.addr", "endpoint", "fields.endpoint")
	if addr == "" {
		addr = peerAddrFromText(rawLine)
	}
	ip, port, ok := parsePeerEndpoint(addr)
	if !ok || skipPeerIP(ip) {
		return
	}
	dir := "out"
	if strings.Contains(hay, "inbound") || strings.Contains(hay, "incoming") || strings.Contains(hay, "accepted") || strings.Contains(hay, "accept") {
		dir = "in"
	}
	key := ip + ":" + strconv.Itoa(port) + ":" + dir
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.livePeers == nil {
		t.livePeers = make(map[string]observedPeer)
	}
	if kind == peerLogDown {
		delete(t.livePeers, key)
		return
	}
	t.livePeers[key] = observedPeer{IP: ip, Port: port, Direction: dir, SeenAt: time.Now().UTC()}
}

type peerLogKind int

const (
	peerLogIgnore peerLogKind = iota
	peerLogUp
	peerLogDown
)

func classifyPeerLog(hay string) peerLogKind {
	if hay == "" {
		return peerLogIgnore
	}
	// Gossiped addresses are not live sockets.
	if strings.Contains(hay, "sharing.sent") || strings.Contains(hay, "sharing.received") || strings.Contains(hay, "peer.added") {
		return peerLogIgnore
	}
	if strings.Contains(hay, "connect_failed") || strings.Contains(hay, "connect.failed") ||
		strings.Contains(hay, "disconnect") || strings.Contains(hay, "disconnected") ||
		strings.Contains(hay, "peer.closed") || strings.Contains(hay, "connection_closed") ||
		strings.Contains(hay, "peer.dropped") {
		return peerLogDown
	}
	if strings.Contains(hay, "manager.peer.connect") || strings.Contains(hay, "peer.connect") ||
		strings.Contains(hay, "peer.connected") || strings.Contains(hay, "peer.established") ||
		strings.Contains(hay, "inbound.connected") {
		return peerLogUp
	}
	return peerLogIgnore
}

func peerAddrFromText(line string) string {
	if m := rePeerQuoted.FindStringSubmatch(line); len(m) == 2 {
		return m[1]
	}
	return ""
}

var (
	reSlot       = regexp.MustCompile(`\bslot[=: ]+(\d+)`)
	reHeight     = regexp.MustCompile(`\b(?:block_height|blockHeight|height)[=: ]+(\d+)`)
	reEpoch      = regexp.MustCompile(`\bepoch[=: ]+(\d+)`)
	rePeerQuoted = regexp.MustCompile(`peer="([^"]+)"`)
)

func (t *logTailer) ingestTextTip(line string) {
	if !strings.Contains(line, "tip.adopt") && !strings.Contains(line, "block_height") {
		return
	}
	tip := tipInfo{Source: "amaru.log_text", Message: trimLog(line), ObservedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	if m := reSlot.FindStringSubmatch(line); len(m) == 2 {
		if n, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			tip.Slot = &n
		}
	}
	if m := reHeight.FindStringSubmatch(line); len(m) == 2 {
		if n, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			tip.Height = &n
		}
	}
	if m := reEpoch.FindStringSubmatch(line); len(m) == 2 {
		if n, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			tip.Epoch = &n
		}
	}
	if tip.Slot == nil && tip.Height == nil {
		return
	}
	t.mu.Lock()
	t.lastTip = tip
	t.mu.Unlock()
}

func flattenJSON(prefix string, v any, out map[string]any) {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			key := k
			if prefix != "" {
				key = prefix + "." + k
			}
			flattenJSON(key, child, out)
		}
	default:
		if prefix != "" {
			out[prefix] = v
		}
	}
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			switch t := v.(type) {
			case string:
				if s := strings.TrimSpace(t); s != "" {
					return s
				}
			}
		}
	}
	return ""
}

func firstInt(m map[string]any, keys ...string) *int64 {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if n, ok := asInt64(v); ok {
				return &n
			}
		}
	}
	return nil
}

func asInt64(v any) (int64, bool) {
	switch t := v.(type) {
	case float64:
		return int64(t), true
	case json.Number:
		n, err := t.Int64()
		return n, err == nil
	case int64:
		return t, true
	case int:
		return int64(t), true
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(t), 10, 64)
		return n, err == nil
	}
	return 0, false
}

func normalizeTime(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Now().UTC().Format(time.RFC3339Nano)
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if ts, err := time.Parse(layout, s); err == nil {
			return ts.UTC().Format(time.RFC3339Nano)
		}
	}
	return s
}

func trimLog(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > recentLogChars {
		return s[:recentLogChars] + "…"
	}
	return s
}

type bootstrapInfo struct {
	Complete        bool     `json:"complete"`
	InProgress      bool     `json:"in_progress"`
	MarkerPresent   bool     `json:"marker_present"`
	LogAvailable    bool     `json:"log_available"`
	Phase           string   `json:"phase"`
	Detail          string   `json:"detail"`
	Percent         *float64 `json:"percent"`
	ElapsedHuman    string   `json:"elapsed_human,omitempty"`
	Source          string   `json:"source"`
	RecentLines     []string `json:"recent_lines"`
	MeasurementNote string   `json:"measurement_note"`
}

var (
	ansiCSI    = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	rePercent  = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*%`)
	reEpochLog = regexp.MustCompile(`(?i)epoch\s+(\d+)`)
)

func readBootstrap(dataDir string, marker bool, phase string) bootstrapInfo {
	info := bootstrapInfo{
		Complete:        marker,
		MarkerPresent:   marker,
		Phase:           "idle",
		Source:          "marker",
		MeasurementNote: "Bootstrap progress is parsed from .idefy-bootstrap.log when present. Percent is shown only when the log contains one.",
	}
	logPath := dataDir + "/.idefy-bootstrap.log"
	b, err := os.ReadFile(logPath)
	if err == nil && len(b) > 0 {
		info.LogAvailable = true
		info.Source = "bootstrap_log"
		text := stripANSI(string(b))
		info.RecentLines = lastNonEmptyLines(text, 8)
		if p := lastPercent(text); p != nil {
			info.Percent = p
		}
		low := strings.ToLower(text)
		switch {
		case strings.Contains(low, "bootstrap completed") || strings.Contains(low, "completed at epoch"):
			info.Phase = "complete"
			info.Detail = "Bootstrap log reports completion."
		case strings.Contains(low, "download"):
			info.Phase = "downloading"
			info.Detail = "Downloading Mithril-derived snapshots."
		case strings.Contains(low, "unpack") || strings.Contains(low, "import"):
			info.Phase = "importing"
			info.Detail = "Importing snapshots into chain/ledger stores."
		default:
			info.Phase = "running"
			info.Detail = "Bootstrap log is present."
		}
		if m := reEpochLog.FindAllStringSubmatch(text, -1); len(m) > 0 {
			last := m[len(m)-1][1]
			if info.Detail != "" {
				info.Detail += " Last mentioned epoch: " + last + "."
			}
		}
	}

	switch {
	case marker:
		info.Complete = true
		info.InProgress = false
		if info.Phase == "idle" || info.Phase == "running" || info.Phase == "downloading" || info.Phase == "importing" {
			info.Phase = "complete"
			info.Detail = "First-boot Mithril bootstrap already finished. Restarts skip this step."
		}
	case phase == "bootstrapping" || info.Phase == "downloading" || info.Phase == "importing" || info.Phase == "running":
		info.InProgress = true
		if info.Phase == "idle" {
			info.Phase = "bootstrapping"
			info.Detail = "Entrypoint reports bootstrap in progress."
		}
	case phase == "bootstrap_failed":
		info.Phase = "failed"
		info.Detail = "Bootstrap failed. The entrypoint will retry on the next start if stores are still incomplete."
	}
	return info
}

func stripANSI(s string) string {
	return ansiCSI.ReplaceAllString(s, "")
}

func lastPercent(s string) *float64 {
	ms := rePercent.FindAllStringSubmatch(s, -1)
	if len(ms) == 0 {
		return nil
	}
	p, err := strconv.ParseFloat(ms[len(ms)-1][1], 64)
	if err != nil {
		return nil
	}
	if p < 0 {
		p = 0
	}
	if p > 100 {
		p = 100
	}
	return &p
}

func lastNonEmptyLines(s string, n int) []string {
	parts := strings.Split(s, "\n")
	out := make([]string, 0, n)
	for i := len(parts) - 1; i >= 0 && len(out) < n; i-- {
		line := strings.TrimSpace(strings.ReplaceAll(parts[i], "\r", ""))
		if line == "" {
			continue
		}
		out = append([]string{trimLog(line)}, out...)
	}
	return out
}
