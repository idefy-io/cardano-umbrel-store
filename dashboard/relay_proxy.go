// IDEFY Cardano Data Node - multi-relay TCP failover proxy (v0.3).
// Zero-dependency Go standard library Ouroboros-safe raw TCP proxy with
// standby health probing, TCP-drop & tip-stall automatic failover, and
// persistent user-configurable relay pool (/dashboard-data/relays.json).
package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type relayConfigFile struct {
	Relays []relayEntry `json:"relays"`
}

type relayEntry struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
	Custom  bool   `json:"custom"`
}

type relayState struct {
	entry       relayEntry
	status      string // active | healthy | unreachable | probing
	rttMs       *int64
	lastProbeAt time.Time
	lastError   string
	tunnelStart time.Time
	bytesIn     atomic.Int64
	bytesOut    atomic.Int64
}

type RelayTelemetry struct {
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Address             string `json:"address"`
	Role                string `json:"role"`   // active | standby
	Status              string `json:"status"` // active | healthy | unreachable | probing
	RTTMs               *int64 `json:"rtt_ms"`
	TunnelUptimeSeconds *int64 `json:"tunnel_uptime_seconds"`
	BytesIn             int64  `json:"bytes_in"`
	BytesOut            int64  `json:"bytes_out"`
	LastProbeAt         string `json:"last_probe_at,omitempty"`
	LastError           string `json:"last_error,omitempty"`
	Custom              bool   `json:"custom"`
}

type RelayPoolStatus struct {
	ProxyListen           string           `json:"proxy_listen"`
	ActiveRelayID         string           `json:"active_relay_id"`
	FailoverCount         int              `json:"failover_count"`
	LastFailoverAt        string           `json:"last_failover_at,omitempty"`
	LastFailoverReason    string           `json:"last_failover_reason,omitempty"`
	StallThresholdSeconds int64            `json:"stall_threshold_seconds"`
	ActiveTunnels         int              `json:"active_tunnels"`
	HealthyCount          int              `json:"healthy_count"`
	StandbyHealthyCount   int              `json:"standby_healthy_count"`
	UnreachableCount      int              `json:"unreachable_count"`
	Relays                []RelayTelemetry `json:"relays"`
}

type proxyConfig struct {
	listenAddr     string
	configPath     string
	probeInterval  time.Duration
	stallThreshold int64
	cooldown       time.Duration
	allowLoopback  bool
	network        string
}

type activeTunnel struct {
	local  net.Conn
	remote net.Conn
	gen    uint64
}

type relayProxy struct {
	cfg proxyConfig

	mu                 sync.Mutex
	relays             []*relayState
	activeID           string
	failoverCount      int
	lastFailoverAt     time.Time
	lastFailoverReason string
	tunnelGen          uint64
	tunnels            map[*activeTunnel]struct{}
	listener           net.Listener
	boundAddr          string
}

func defaultRelaysForNetwork(network string) []relayEntry {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "mainnet":
		return []relayEntry{
			{ID: "cf-mainnet", Name: "Cardano Foundation", Address: "backbone.mainnet.cardanofoundation.org:3001", Custom: false},
			{ID: "iog-mainnet", Name: "IOG Backbone", Address: "backbone.cardano.iog.io:3001", Custom: false},
		}
	default: // Preprod
		return []relayEntry{
			{ID: "cf-preprod", Name: "Cardano Foundation", Address: "preprod-node.world.dev.cardano.org:30000", Custom: false},
			{ID: "demeter-preprod", Name: "Demeter (TxPipe)", Address: "relay.cnode-m1.demeter.run:3001", Custom: false},
		}
	}
}

func newRelayProxy(cfg proxyConfig) *relayProxy {
	p := &relayProxy{
		cfg:     cfg,
		tunnels: make(map[*activeTunnel]struct{}),
	}
	entries := p.loadRelaysFromDisk()
	if len(entries) == 0 {
		entries = defaultRelaysForNetwork(cfg.network)
		_ = p.saveRelaysEntries(entries)
	}
	for _, e := range entries {
		p.relays = append(p.relays, &relayState{
			entry:  e,
			status: "probing",
		})
	}
	if len(p.relays) > 0 {
		p.activeID = p.relays[0].entry.ID
	}
	return p
}

func (p *relayProxy) loadRelaysFromDisk() []relayEntry {
	if p.cfg.configPath == "" {
		return nil
	}
	b, err := os.ReadFile(p.cfg.configPath)
	if err != nil {
		return nil
	}
	var cf relayConfigFile
	if err := json.Unmarshal(b, &cf); err != nil {
		log.Printf("relay-proxy: ignoring malformed %s: %v", p.cfg.configPath, err)
		return nil
	}
	var valid []relayEntry
	seen := make(map[string]bool)
	for _, e := range cf.Relays {
		if e.ID == "" || seen[e.ID] {
			continue
		}
		if _, _, err := p.validateRelay(e.Name, e.Address); err != nil {
			log.Printf("relay-proxy: skipping invalid persisted relay %q (%q): %v", e.Name, e.Address, err)
			continue
		}
		seen[e.ID] = true
		valid = append(valid, e)
	}
	return valid
}

func (p *relayProxy) saveRelaysLocked() error {
	entries := make([]relayEntry, 0, len(p.relays))
	for _, r := range p.relays {
		entries = append(entries, r.entry)
	}
	return p.saveRelaysEntries(entries)
}

func (p *relayProxy) saveRelaysEntries(entries []relayEntry) error {
	if p.cfg.configPath == "" {
		return nil
	}
	dir := filepath.Dir(p.cfg.configPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(relayConfigFile{Relays: entries}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := p.cfg.configPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p.cfg.configPath)
}

// validateRelay checks label and host:port, blocking malformed addresses,
// unspecified/link-local/metadata/multicast IPs, and loopback unless
// ALLOW_LOOPBACK_RELAYS=1 is set for local smoke testing.
func (p *relayProxy) validateRelay(name, address string) (string, string, error) {
	name = strings.TrimSpace(name)
	address = strings.TrimSpace(address)
	if len(name) == 0 || len(name) > 64 {
		return "", "", errors.New("relay name must be 1 to 64 characters")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return "", "", errors.New("relay name contains invalid control characters")
		}
	}
	host, portStr, err := net.SplitHostPort(address)
	if err != nil {
		return "", "", errors.New("address must be in host:port format")
	}
	host = strings.TrimSpace(host)
	if host == "" || strings.ContainsAny(host, " \t\r\n/@\\") || strings.Contains(host, "..") {
		return "", "", errors.New("invalid relay host")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", "", errors.New("port must be between 1 and 65535")
	}
	lower := strings.ToLower(strings.TrimSuffix(host, "."))
	if lower == "metadata.google.internal" || lower == "metadata" || lower == "instance-data" {
		return "", "", errors.New("metadata endpoints are not allowed")
	}
	if !p.cfg.allowLoopback && (lower == "localhost" || strings.HasSuffix(lower, ".localhost")) {
		return "", "", errors.New("loopback relay addresses are not allowed")
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsUnspecified() {
			return "", "", errors.New("unspecified IP addresses are not allowed")
		}
		if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
			return "", "", errors.New("link-local, metadata, and multicast IP addresses are not allowed")
		}
		if ip.IsLoopback() && !p.cfg.allowLoopback {
			return "", "", errors.New("loopback relay addresses are not allowed")
		}
	} else {
		for _, ch := range lower {
			ok := (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '.'
			if !ok {
				return "", "", errors.New("relay hostname contains invalid characters")
			}
		}
		if strings.HasPrefix(lower, "-") || strings.HasSuffix(lower, "-") || strings.HasPrefix(lower, ".") {
			return "", "", errors.New("invalid relay hostname")
		}
	}
	return name, net.JoinHostPort(host, strconv.Itoa(port)), nil
}

func (p *relayProxy) Start() error {
	go p.probeLoop()

	listen := strings.TrimSpace(p.cfg.listenAddr)
	if listen == "" || strings.EqualFold(listen, "off") || strings.EqualFold(listen, "disabled") {
		return nil
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return fmt.Errorf("listen %s: %w", listen, err)
	}
	p.mu.Lock()
	p.listener = ln
	p.boundAddr = ln.Addr().String()
	p.mu.Unlock()
	log.Printf("relay-proxy: listening on %s (active=%s)", p.boundAddr, p.activeID)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				if errors.Is(err, net.ErrClosed) {
					return
				}
				time.Sleep(50 * time.Millisecond)
				continue
			}
			go p.handleConn(conn)
		}
	}()
	return nil
}

func (p *relayProxy) probeLoop() {
	p.probeAll()
	interval := p.cfg.probeInterval
	if interval < time.Second {
		interval = time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for range t.C {
		p.probeAll()
	}
}

func (p *relayProxy) probeAll() {
	p.mu.Lock()
	targets := make([]relayEntry, len(p.relays))
	for i, r := range p.relays {
		targets[i] = r.entry
	}
	p.mu.Unlock()

	var wg sync.WaitGroup
	for _, entry := range targets {
		wg.Add(1)
		go func(e relayEntry) {
			defer wg.Done()
			p.probeOne(e.ID, e.Address)
		}(entry)
	}
	wg.Wait()

	// If active relay is unreachable and has no live tunnel, promote a healthy standby.
	p.mu.Lock()
	active := p.findByIDLocked(p.activeID)
	if active != nil && active.status == "unreachable" && len(p.tunnels) == 0 {
		if p.lastFailoverAt.IsZero() || time.Since(p.lastFailoverAt) >= p.cfg.cooldown {
			p.failoverLocked("probe_unreachable", "")
		}
	}
	p.mu.Unlock()
}

func (p *relayProxy) probeOne(id, address string) bool {
	start := time.Now()
	conn, err := net.DialTimeout("tcp", address, 3*time.Second)
	rtt := time.Since(start).Milliseconds()
	if rtt < 1 {
		rtt = 1
	}
	now := time.Now()
	if conn != nil {
		_ = conn.Close()
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.findByIDLocked(id)
	if r == nil {
		return false
	}
	r.lastProbeAt = now
	if err != nil {
		r.rttMs = nil
		r.lastError = err.Error()
		r.status = "unreachable"
		return false
	}
	r.rttMs = &rtt
	r.lastError = ""
	if r.entry.ID == p.activeID {
		r.status = "active"
	} else {
		r.status = "healthy"
	}
	return true
}

func (p *relayProxy) handleConn(local net.Conn) {
	defer local.Close()

	relay, gen := p.currentActive()
	if relay == nil {
		return
	}

	start := time.Now()
	remote, err := net.DialTimeout("tcp", relay.entry.Address, 3*time.Second)
	if err != nil {
		p.mu.Lock()
		relay.status = "unreachable"
		relay.rttMs = nil
		relay.lastError = err.Error()
		relay.lastProbeAt = time.Now()
		switched := p.failoverLocked("tcp_dial_failed", "")
		nextRelay := p.findByIDLocked(p.activeID)
		gen = p.tunnelGen
		p.mu.Unlock()

		if !switched || nextRelay == nil {
			return
		}
		relay = nextRelay
		start = time.Now()
		remote, err = net.DialTimeout("tcp", relay.entry.Address, 3*time.Second)
		if err != nil {
			p.mu.Lock()
			relay.status = "unreachable"
			relay.rttMs = nil
			relay.lastError = err.Error()
			relay.lastProbeAt = time.Now()
			p.mu.Unlock()
			return
		}
	}
	defer remote.Close()

	rtt := time.Since(start).Milliseconds()
	if rtt < 1 {
		rtt = 1
	}
	tun := &activeTunnel{local: local, remote: remote, gen: gen}

	p.mu.Lock()
	relay.status = "active"
	relay.rttMs = &rtt
	relay.lastError = ""
	relay.lastProbeAt = time.Now()
	if relay.tunnelStart.IsZero() {
		relay.tunnelStart = time.Now()
	}
	p.tunnels[tun] = struct{}{}
	p.mu.Unlock()

	defer func() {
		p.mu.Lock()
		delete(p.tunnels, tun)
		if len(p.tunnels) == 0 && relay.entry.ID == p.activeID {
			relay.tunnelStart = time.Time{}
		}
		p.mu.Unlock()
	}()

	remoteDone := make(chan error, 1)
	localDone := make(chan error, 1)

	go func() {
		_, err := io.Copy(&countingWriter{w: remote, counter: &relay.bytesOut}, local)
		localDone <- err
	}()
	go func() {
		_, err := io.Copy(&countingWriter{w: local, counter: &relay.bytesIn}, remote)
		remoteDone <- err
	}()

	var remoteDropped bool
	select {
	case <-remoteDone:
		remoteDropped = true
	case <-localDone:
	}

	_ = local.Close()
	_ = remote.Close()

	// If the upstream dropped unexpectedly (not caused by our own forceCloseTunnels),
	// immediately probe it; if it's down, fail over to the healthiest standby.
	if remoteDropped {
		p.mu.Lock()
		stillSameGen := (p.tunnelGen == gen) && (p.activeID == relay.entry.ID)
		addr := relay.entry.Address
		id := relay.entry.ID
		p.mu.Unlock()

		if stillSameGen {
			if !p.probeOne(id, addr) {
				p.mu.Lock()
				if p.activeID == id {
					p.failoverLocked("tcp_drop", "")
				}
				p.mu.Unlock()
			}
		}
	}
}

type countingWriter struct {
	w       io.Writer
	counter *atomic.Int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if n > 0 {
		c.counter.Add(int64(n))
	}
	return n, err
}

func (p *relayProxy) currentActive() (*relayState, uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.findByIDLocked(p.activeID), p.tunnelGen
}

func (p *relayProxy) findByIDLocked(id string) *relayState {
	for _, r := range p.relays {
		if r.entry.ID == id {
			return r
		}
	}
	return nil
}

// CheckTipStall triggers automatic failover if MiniBF reports a tip older than
// stallThresholdSeconds, a healthy standby relay exists, and cooldown elapsed.
func (p *relayProxy) CheckTipStall(minibfReachable bool, tipAgeSeconds *int64) bool {
	if !minibfReachable || tipAgeSeconds == nil || *tipAgeSeconds <= p.cfg.stallThreshold {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.lastFailoverAt.IsZero() && time.Since(p.lastFailoverAt) < p.cfg.cooldown {
		return false
	}
	hasHealthyStandby := false
	for _, r := range p.relays {
		if r.entry.ID != p.activeID && r.status == "healthy" {
			hasHealthyStandby = true
			break
		}
	}
	if !hasHealthyStandby {
		return false
	}
	return p.failoverLocked("tip_stall", "")
}

// ManualFailover switches immediately to targetID (or next healthy standby).
func (p *relayProxy) ManualFailover(targetID string) (RelayPoolStatus, error) {
	p.mu.Lock()
	if len(p.relays) < 2 {
		p.mu.Unlock()
		return p.Status(), errors.New("at least two relays are required to fail over")
	}
	if targetID != "" {
		if p.findByIDLocked(targetID) == nil {
			p.mu.Unlock()
			return p.Status(), errors.New("target relay not found")
		}
		if targetID == p.activeID {
			p.mu.Unlock()
			return p.Status(), errors.New("target relay is already active")
		}
	}
	if !p.failoverLocked("manual", targetID) {
		p.mu.Unlock()
		return p.Status(), errors.New("no standby relay available")
	}
	p.mu.Unlock()
	return p.Status(), nil
}

func (p *relayProxy) failoverLocked(reason, targetID string) bool {
	var next *relayState
	if targetID != "" {
		next = p.findByIDLocked(targetID)
	} else {
		for _, r := range p.relays {
			if r.entry.ID != p.activeID && r.status == "healthy" {
				next = r
				break
			}
		}
		if next == nil && reason == "manual" {
			for _, r := range p.relays {
				if r.entry.ID != p.activeID {
					next = r
					break
				}
			}
		}
	}
	if next == nil || next.entry.ID == p.activeID {
		return false
	}

	prev := p.findByIDLocked(p.activeID)
	if prev != nil {
		prev.tunnelStart = time.Time{}
		if prev.status == "active" {
			prev.status = "healthy"
		}
	}

	p.activeID = next.entry.ID
	if next.status == "healthy" || next.status == "probing" {
		next.status = "active"
	}
	p.failoverCount++
	p.lastFailoverAt = time.Now()
	p.lastFailoverReason = reason
	p.tunnelGen++

	for tun := range p.tunnels {
		_ = tun.local.Close()
		_ = tun.remote.Close()
	}
	log.Printf("relay-proxy: failover #%d (%s) -> %s (%s)", p.failoverCount, reason, next.entry.Name, next.entry.Address)
	return true
}

func (p *relayProxy) AddRelay(name, address string) (RelayPoolStatus, error) {
	cleanName, cleanAddr, err := p.validateRelay(name, address)
	if err != nil {
		return RelayPoolStatus{}, err
	}
	p.mu.Lock()
	for _, r := range p.relays {
		if strings.EqualFold(r.entry.Address, cleanAddr) {
			p.mu.Unlock()
			return RelayPoolStatus{}, errors.New("a relay with that address already exists in the pool")
		}
	}
	if len(p.relays) >= 16 {
		p.mu.Unlock()
		return RelayPoolStatus{}, errors.New("maximum of 16 relays reached")
	}
	id := "custom-" + shortRandHex(4)
	rs := &relayState{
		entry: relayEntry{
			ID:      id,
			Name:    cleanName,
			Address: cleanAddr,
			Custom:  true,
		},
		status: "probing",
	}
	p.relays = append(p.relays, rs)
	if p.activeID == "" {
		p.activeID = id
	}
	saveErr := p.saveRelaysLocked()
	p.mu.Unlock()

	if saveErr != nil {
		log.Printf("relay-proxy: warning saving relays.json: %v", saveErr)
	}
	p.probeOne(id, cleanAddr)
	return p.Status(), nil
}

func (p *relayProxy) ReorderRelays(order []string) (RelayPoolStatus, error) {
	p.mu.Lock()
	if len(order) != len(p.relays) {
		p.mu.Unlock()
		return RelayPoolStatus{}, errors.New("order must include every relay id exactly once")
	}
	byID := make(map[string]*relayState, len(p.relays))
	for _, r := range p.relays {
		byID[r.entry.ID] = r
	}
	seen := make(map[string]bool, len(order))
	reordered := make([]*relayState, 0, len(order))
	for _, id := range order {
		rs, ok := byID[id]
		if !ok || seen[id] {
			p.mu.Unlock()
			return RelayPoolStatus{}, errors.New("invalid or duplicate relay id in order")
		}
		seen[id] = true
		reordered = append(reordered, rs)
	}
	p.relays = reordered
	saveErr := p.saveRelaysLocked()
	p.mu.Unlock()

	if saveErr != nil {
		log.Printf("relay-proxy: warning saving relays.json: %v", saveErr)
	}
	return p.Status(), nil
}

func (p *relayProxy) DeleteRelay(id string) (RelayPoolStatus, error) {
	p.mu.Lock()
	idx := -1
	for i, r := range p.relays {
		if r.entry.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		p.mu.Unlock()
		return RelayPoolStatus{}, errors.New("relay not found")
	}
	if !p.relays[idx].entry.Custom {
		p.mu.Unlock()
		return RelayPoolStatus{}, errors.New("built-in default relays cannot be deleted")
	}
	if len(p.relays) <= 1 {
		p.mu.Unlock()
		return RelayPoolStatus{}, errors.New("cannot delete the last remaining relay")
	}
	if p.activeID == id {
		for _, r := range p.relays {
			if r.entry.ID != id {
				p.failoverLocked("relay_removed", r.entry.ID)
				break
			}
		}
	}
	p.relays = append(p.relays[:idx], p.relays[idx+1:]...)
	saveErr := p.saveRelaysLocked()
	p.mu.Unlock()

	if saveErr != nil {
		log.Printf("relay-proxy: warning saving relays.json: %v", saveErr)
	}
	return p.Status(), nil
}

func (p *relayProxy) Status() RelayPoolStatus {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := time.Now()
	out := RelayPoolStatus{
		ProxyListen:           p.boundAddr,
		ActiveRelayID:         p.activeID,
		FailoverCount:         p.failoverCount,
		LastFailoverReason:    p.lastFailoverReason,
		StallThresholdSeconds: p.cfg.stallThreshold,
		ActiveTunnels:         len(p.tunnels),
		Relays:                make([]RelayTelemetry, 0, len(p.relays)),
	}
	if out.ProxyListen == "" {
		out.ProxyListen = p.cfg.listenAddr
	}
	if !p.lastFailoverAt.IsZero() {
		out.LastFailoverAt = p.lastFailoverAt.UTC().Format(time.RFC3339)
	}

	for _, r := range p.relays {
		role := "standby"
		if r.entry.ID == p.activeID {
			role = "active"
		}
		var rttCopy *int64
		if r.rttMs != nil {
			v := *r.rttMs
			rttCopy = &v
		}
		var tunUp *int64
		if role == "active" && !r.tunnelStart.IsZero() {
			v := int64(now.Sub(r.tunnelStart).Seconds())
			if v < 0 {
				v = 0
			}
			tunUp = &v
		}
		var probed string
		if !r.lastProbeAt.IsZero() {
			probed = r.lastProbeAt.UTC().Format(time.RFC3339)
		}
		switch r.status {
		case "active":
			out.HealthyCount++
		case "healthy":
			out.HealthyCount++
			out.StandbyHealthyCount++
		case "unreachable":
			out.UnreachableCount++
		}
		out.Relays = append(out.Relays, RelayTelemetry{
			ID:                  r.entry.ID,
			Name:                r.entry.Name,
			Address:             r.entry.Address,
			Role:                role,
			Status:              r.status,
			RTTMs:               rttCopy,
			TunnelUptimeSeconds: tunUp,
			BytesIn:             r.bytesIn.Load(),
			BytesOut:            r.bytesOut.Load(),
			LastProbeAt:         probed,
			LastError:           r.lastError,
			Custom:              r.entry.Custom,
		})
	}
	return out
}

func shortRandHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
