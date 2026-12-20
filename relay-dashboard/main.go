// IDEFY Cardano Relay Node - status dashboard (v0.2.0).
// Zero-dependency Go HTTP server: Concept 4 Sovereign Earth + P2P Orbit UI,
// embedded self-hosted D3/TopoJSON/world atlas/fonts, live Prometheus metrics
// from cardano-node 11.2.4, real kernel TCP socket RTT ingestion from
// peers-snapshot.json, 100% offline GeoIP, and in-app Inbound P2P settings
// persistence with graceful zero-Docker-socket node reload.
package main

import (
	"bufio"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed all:web
var webFS embed.FS

const dashboardVersion = "0.2.0"

var startedAt = time.Now()

func init() {
	_ = mime.AddExtensionType(".woff2", "font/woff2")
	_ = mime.AddExtensionType(".svg", "image/svg+xml")
	_ = mime.AddExtensionType(".js", "application/javascript; charset=utf-8")
	_ = mime.AddExtensionType(".json", "application/json; charset=utf-8")
}

func envOr(k, d string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return d
}

type config struct {
	port        string
	metricsURL  string
	ekgAddr     string
	network     string
	inbound     bool
	hostP2PPort int
	ledgerDB    string
	nodeVersion string
	dataDir       string
	peersPath     string
	socketPath    string
	networkMagic  uint32
	blockFlowDemo bool
	timeout       time.Duration
}

func loadConfig() config {
	dataDir := envOr("DASHBOARD_DATA_DIR", "/dashboard-data")
	peersPath := envOr("PEERS_SNAPSHOT_PATH", filepath.Join(dataDir, "peers-snapshot.json"))
	hostPort, err := strconv.Atoi(envOr("HOST_P2P_PORT", "30001"))
	if err != nil || hostPort <= 0 || hostPort > 65535 {
		hostPort = 30001
	}
	return config{
		port:        envOr("PORT", "3202"),
		metricsURL:  envOr("NODE_METRICS_URL", "http://node:12798/metrics"),
		ekgAddr:     envOr("NODE_EKG_ADDR", "node:12788"),
		network:     envOr("CARDANO_NETWORK", "Preprod"),
		inbound:     strings.EqualFold(envOr("INBOUND_P2P", "disabled"), "enabled"),
		hostP2PPort: hostPort,
		ledgerDB:    envOr("LEDGER_DB_BACKEND", "UTxO-HD LSM"),
		nodeVersion: envOr("CARDANO_NODE_VERSION", "11.2.4"),
		dataDir:       dataDir,
		peersPath:     peersPath,
		socketPath:    resolveSocketPath(),
		networkMagic:  resolveNetworkMagic(envOr("CARDANO_NETWORK", "Preprod"), os.Getenv("CARDANO_NETWORK_MAGIC")),
		blockFlowDemo: envOr("IDEFY_BLOCKFLOW_DEMO", "") == "1" || strings.EqualFold(envOr("IDEFY_BLOCKFLOW_DEMO", ""), "true"),
		timeout:       3 * time.Second,
	}
}

// ---------- Persistent Relay Settings ----------

type relaySettings struct {
	InboundP2P  bool    `json:"inbound_p2p"`
	RelayLabel  string  `json:"relay_label"`
	RelayRegion string  `json:"relay_region"`
	RelayLat    float64 `json:"relay_lat"`
	RelayLon    float64 `json:"relay_lon"`
	UpdatedAt   string  `json:"updated_at,omitempty"`
}

type settingsResponse struct {
	relaySettings
	HostP2PPort   int    `json:"host_p2p_port"`
	ContainerPort int    `json:"container_p2p_port"`
	DiffusionMode string `json:"diffusion_mode"`
	PeerSharing   bool   `json:"peer_sharing"`
	ReloadPending bool   `json:"reload_pending"`
}

func defaultSettings(envInbound bool) relaySettings {
	return relaySettings{
		InboundP2P:  envInbound,
		RelayLabel:  "YOUR RELAY",
		RelayRegion: "Local Relay",
		RelayLat:    33.45,
		RelayLon:    -112.07,
	}
}

func (s *server) settingsPath() string {
	return filepath.Join(s.cfg.dataDir, "relay-settings.json")
}

func (s *server) reloadMarkerPath() string {
	return filepath.Join(s.cfg.dataDir, ".reload-requested")
}

func (s *server) loadSettings() relaySettings {
	def := defaultSettings(s.cfg.inbound)
	b, err := os.ReadFile(s.settingsPath())
	if err != nil {
		return def
	}
	var st relaySettings
	if err := json.Unmarshal(b, &st); err != nil {
		return def
	}
	st.RelayLabel = strings.TrimSpace(st.RelayLabel)
	if st.RelayLabel == "" {
		st.RelayLabel = def.RelayLabel
	}
	st.RelayRegion = strings.TrimSpace(st.RelayRegion)
	if st.RelayRegion == "" {
		st.RelayRegion = def.RelayRegion
	}
	if math.IsNaN(st.RelayLat) || st.RelayLat < -90 || st.RelayLat > 90 {
		st.RelayLat = def.RelayLat
	}
	if math.IsNaN(st.RelayLon) || st.RelayLon < -180 || st.RelayLon > 180 {
		st.RelayLon = def.RelayLon
	}
	return st
}

func atomicWriteFile(dst string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func (s *server) reloadPending() bool {
	_, err := os.Stat(s.reloadMarkerPath())
	return err == nil
}

func (s *server) buildSettingsResponse(st relaySettings) settingsResponse {
	mode := "InitiatorOnly"
	if st.InboundP2P {
		mode = "InitiatorAndResponder"
	}
	return settingsResponse{
		relaySettings: st,
		HostP2PPort:   s.cfg.hostP2PPort,
		ContainerPort: 3001,
		DiffusionMode: mode,
		PeerSharing:   st.InboundP2P,
		ReloadPending: s.reloadPending(),
	}
}

// ---------- Prometheus text parsing ----------

type sample struct {
	name   string
	labels string
	value  float64
}

func parseProm(r io.Reader) []sample {
	var out []sample
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var name, labels, rest string
		if i := strings.IndexByte(line, '{'); i >= 0 {
			j := strings.LastIndexByte(line, '}')
			if j < i {
				continue
			}
			name, labels, rest = line[:i], line[i+1:j], line[j+1:]
		} else {
			k := strings.IndexAny(line, " 	")
			if k < 0 {
				continue
			}
			name, rest = line[:k], line[k:]
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		v, err := strconv.ParseFloat(fields[0], 64)
		if err != nil {
			continue
		}
		out = append(out, sample{name: strings.TrimSpace(name), labels: labels, value: v})
	}
	return out
}

func metric(samples []sample, suffix string) *float64 {
	for _, s := range samples {
		if s.name == suffix || strings.HasSuffix(s.name, "_"+suffix) || strings.HasSuffix(s.name, "."+suffix) {
			v := s.value
			return &v
		}
	}
	return nil
}

func metricAny(samples []sample, suffixes ...string) *float64 {
	for _, s := range suffixes {
		if v := metric(samples, s); v != nil {
			return v
		}
	}
	return nil
}

func asInt(v *float64) *int64 {
	if v == nil {
		return nil
	}
	i := int64(math.Round(*v))
	return &i
}

// ---------- Peer Snapshot Ingestion ----------

type rawPeer struct {
	IP        string   `json:"ip"`
	Port      int      `json:"port"`
	LocalPort int      `json:"localPort"`
	Direction string   `json:"direction"`
	RttMs     *float64 `json:"rttMs"`
	State     string   `json:"state"`
}

type rawPeersSnapshot struct {
	CollectedAt string    `json:"collectedAt"`
	Source      string    `json:"source"`
	Peers       []rawPeer `json:"peers"`
}

type peerEntry struct {
	ID        string   `json:"id"`
	IP        string   `json:"ip"`
	Port      int      `json:"port"`
	Direction string   `json:"direction"` // "out" | "in"
	Code      string   `json:"code"`
	Region    string   `json:"region"`
	Lat       *float64 `json:"lat"`
	Lon       *float64 `json:"lon"`
	Mapped    bool     `json:"mapped"`
	RttMs     *float64 `json:"rttMs"`
	State     string   `json:"state"`
}

func (s *server) loadPeerSnapshot() ([]peerEntry, *float64, int, int, *int64, string) {
	b, err := os.ReadFile(s.cfg.peersPath)
	if err != nil {
		return []peerEntry{}, nil, 0, 0, nil, ""
	}
	var snap rawPeersSnapshot
	if err := json.Unmarshal(b, &snap); err != nil {
		return []peerEntry{}, nil, 0, 0, nil, ""
	}

	var ageSec *int64
	if snap.CollectedAt != "" {
		if t, err := time.Parse(time.RFC3339, snap.CollectedAt); err == nil {
			a := int64(time.Since(t).Seconds())
			if a < 0 {
				a = 0
			}
			ageSec = &a
		}
	}

	// Deduplicate by ip:port:direction, keeping lowest RTT if duplicated
	type pkey struct {
		ip   string
		port int
		dir  string
	}
	seen := make(map[pkey]rawPeer, len(snap.Peers))
	for _, p := range snap.Peers {
		ip := strings.TrimSpace(p.IP)
		if ip == "" {
			continue
		}
		dir := "out"
		if strings.EqualFold(p.Direction, "in") || p.LocalPort == 3001 {
			dir = "in"
		}
		k := pkey{ip: ip, port: p.Port, dir: dir}
		if prev, ok := seen[k]; ok {
			if prev.RttMs == nil && p.RttMs != nil {
				seen[k] = p
			}
			continue
		}
		p.IP = ip
		p.Direction = dir
		seen[k] = p
	}

	list := make([]peerEntry, 0, len(seen))
	rtts := make([]float64, 0, len(seen))
	outCnt, inCnt := 0, 0
	for _, p := range seen {
		g := lookupGeoIP(p.IP)
		if p.Direction == "in" {
			inCnt++
		} else {
			outCnt++
		}
		var rttCopy *float64
		if p.RttMs != nil && !math.IsNaN(*p.RttMs) && *p.RttMs >= 0 {
			v := math.Round(*p.RttMs*10) / 10
			rttCopy = &v
			rtts = append(rtts, v)
		}
		st := p.State
		if st == "" {
			st = "established"
		}
		list = append(list, peerEntry{
			IP:        p.IP,
			Port:      p.Port,
			Direction: p.Direction,
			Code:      g.Code,
			Region:    g.Region,
			Lat:       g.Lat,
			Lon:       g.Lon,
			Mapped:    g.Mapped,
			RttMs:     rttCopy,
			State:     st,
		})
	}

	// Sort by RTT ascending (nulls last), then IP for deterministic ordering
	sort.Slice(list, func(i, j int) bool {
		ri, rj := list[i].RttMs, list[j].RttMs
		if ri != nil && rj != nil && *ri != *rj {
			return *ri < *rj
		}
		if ri != nil && rj == nil {
			return true
		}
		if ri == nil && rj != nil {
			return false
		}
		return list[i].IP < list[j].IP
	})

	// Assign clean sequential IDs per region code (e.g. FRA-01, IAD-01)
	codeCounts := make(map[string]int)
	for i := range list {
		c := list[i].Code
		codeCounts[c]++
		list[i].ID = fmt.Sprintf("%s-%02d", c, codeCounts[c])
	}

	var medianRtt *float64
	if len(rtts) > 0 {
		sort.Float64s(rtts)
		var m float64
		mid := len(rtts) / 2
		if len(rtts)%2 == 1 {
			m = rtts[mid]
		} else {
			m = (rtts[mid-1] + rtts[mid]) / 2
		}
		m = math.Round(m*10) / 10
		medianRtt = &m
	}

	return list, medianRtt, outCnt, inCnt, ageSec, snap.Source
}

// ---------- Wall-clock Sync Estimation ----------

func estimateSync(network string, slot *int64) (*float64, *int64) {
	if slot == nil || *slot <= 0 {
		return nil, nil
	}
	now := time.Now().Unix()
	var expectedSlot int64
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "mainnet":
		// Shelley start: 2020-07-29T21:44:51Z (epoch 208, slot 4492800), 1 slot/s thereafter
		expectedSlot = 4492800 + (now - 1596059091)
	case "preprod":
		// Preprod Shelley genesis: 2022-06-01T00:00:00Z, 1 slot/s
		expectedSlot = now - 1654041600
	default:
		return nil, nil
	}
	if expectedSlot <= 0 {
		return nil, nil
	}
	diff := expectedSlot - *slot
	if diff < 0 {
		diff = 0
	}
	pct := float64(*slot) / float64(expectedSlot) * 100.0
	if diff <= 120 {
		pct = 100.0
	}
	if pct > 100.0 {
		pct = 100.0
	}
	if pct < 0 {
		pct = 0
	}
	pct = math.Round(pct*10) / 10
	return &pct, &diff
}

// ---------- status model ----------

type peers struct {
	Hot      *int64 `json:"hot"`
	Warm     *int64 `json:"warm"`
	Cold     *int64 `json:"cold"`
	Inbound  *int64 `json:"inbound"`
	Outbound *int64 `json:"outbound"`
	Duplex   *int64 `json:"duplex,omitempty"`
}

type chain struct {
	Block          *int64   `json:"block"`
	Slot           *int64   `json:"slot"`
	Epoch          *int64   `json:"epoch"`
	SlotInEpoch    *int64   `json:"slotInEpoch"`
	Density        *float64 `json:"density"`
	TxsMempool     *int64   `json:"txsInMempool"`
	SyncProgress   *float64 `json:"syncProgress"`
	TipAgeSec      *int64   `json:"tipAgeSeconds"`
	BlockDelayMs   *float64 `json:"blockDelayMs"`
	BlockDelayCdf1 *float64 `json:"blockDelayCdfOne,omitempty"`
	LateBlocks     *int64   `json:"lateBlocks,omitempty"`
}

type relayLoc struct {
	Label  string  `json:"label"`
	Region string  `json:"region"`
	Lat    float64 `json:"lat"`
	Lon    float64 `json:"lon"`
}

type status struct {
	DashboardVersion   string      `json:"dashboardVersion"`
	App                string      `json:"app"`
	NodeVersion        string      `json:"nodeVersion"`
	LedgerBackend      string      `json:"ledgerBackend"`
	Network            string      `json:"network"`
	State              string      `json:"state"` // offline | bootstrapping | syncing | synced | reloading
	MetricsReachable   bool        `json:"metricsReachable"`
	EKGReachable       bool        `json:"ekgReachable"`
	InboundP2P         string      `json:"inboundP2P"` // disabled | enabled
	P2PMode            string      `json:"p2pMode"`
	HostP2PPort        int         `json:"hostP2PPort"`
	ReloadPending      bool        `json:"reloadPending"`
	Relay              relayLoc    `json:"relay"`
	Chain              chain       `json:"chain"`
	Peers              peers       `json:"peers"`
	PeerList           []peerEntry `json:"peerList"`
	MedianRttMs        *float64    `json:"medianRttMs"`
	SocketOutbound     int         `json:"socketOutbound"`
	SocketInbound      int         `json:"socketInbound"`
	PeersSnapshotAge   *int64      `json:"peersSnapshotAgeSeconds"`
	PeersSource        string      `json:"peersSource,omitempty"`
	MemoryBytes        *int64      `json:"memoryBytes"`
	NodeUptimeSec      *int64      `json:"nodeUptimeSeconds"`
	Notes              []string    `json:"notes"`
	UpdatedAt          string      `json:"updatedAt"`
}

type server struct {
	cfg       config
	client    *http.Client
	blockFlow *BlockFlowService

	mu       sync.Mutex
	cached   *status
	cachedAt time.Time

	settingsMu sync.Mutex
}

func (s *server) scrape(ctx context.Context) ([]sample, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.metricsURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &httpError{resp.StatusCode}
	}
	return parseProm(io.LimitReader(resp.Body, 8*1024*1024)), nil
}

type httpError struct{ code int }

func (e *httpError) Error() string { return "metrics endpoint returned HTTP " + strconv.Itoa(e.code) }

func (s *server) ekgReachable(ctx context.Context) bool {
	if s.cfg.ekgAddr == "" || strings.EqualFold(s.cfg.ekgAddr, "off") {
		return false
	}
	d := net.Dialer{Timeout: time.Second}
	c, err := d.DialContext(ctx, "tcp", s.cfg.ekgAddr)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func (s *server) invalidateCache() {
	s.mu.Lock()
	s.cached = nil
	s.mu.Unlock()
}

func (s *server) status(ctx context.Context) status {
	s.mu.Lock()
	if s.cached != nil && time.Since(s.cachedAt) < 2*time.Second {
		st := *s.cached
		s.mu.Unlock()
		return st
	}
	s.mu.Unlock()

	s.settingsMu.Lock()
	rset := s.loadSettings()
	reloadPend := s.reloadPending()
	s.settingsMu.Unlock()

	peerList, medRtt, sockOut, sockIn, snapAge, snapSrc := s.loadPeerSnapshot()

	st := status{
		DashboardVersion: dashboardVersion,
		App:              "Cardano Relay Node",
		NodeVersion:      s.cfg.nodeVersion,
		LedgerBackend:    s.cfg.ledgerDB,
		Network:          s.cfg.network,
		State:            "offline",
		InboundP2P:       "disabled",
		P2PMode:          "Outbound-only P2P",
		HostP2PPort:      s.cfg.hostP2PPort,
		ReloadPending:    reloadPend,
		Relay: relayLoc{
			Label:  rset.RelayLabel,
			Region: rset.RelayRegion,
			Lat:    rset.RelayLat,
			Lon:    rset.RelayLon,
		},
		PeerList:         peerList,
		MedianRttMs:      medRtt,
		SocketOutbound:   sockOut,
		SocketInbound:    sockIn,
		PeersSnapshotAge: snapAge,
		PeersSource:      snapSrc,
		Notes:            []string{},
		UpdatedAt:        time.Now().UTC().Format(time.RFC3339),
	}
	if rset.InboundP2P {
		st.InboundP2P = "enabled"
		st.P2PMode = fmt.Sprintf("Inbound TCP 3001 enabled (host :%d)", s.cfg.hostP2PPort)
	}

	samples, err := s.scrape(ctx)
	if err != nil {
		st.Notes = append(st.Notes, "cardano-node metrics unavailable: "+err.Error())
		if reloadPend {
			st.State = "reloading"
		}
	} else {
		st.MetricsReachable = true
		slot := asInt(metric(samples, "slotNum_int"))
		syncPct, tipAge := estimateSync(s.cfg.network, slot)
		// Also honor explicit syncProgress metric if present
		if sp := metricAny(samples, "syncProgress", "syncProgress_real"); sp != nil {
			v := math.Round(*sp*10) / 10
			syncPct = &v
		}
		var blockDelayMs *float64
		if bd := metricAny(samples, "blockfetchclient_blockdelay_s", "blockfetchclient_blockdelay"); bd != nil {
			ms := math.Round(*bd * 1000.0)
			if ms >= 0 {
				blockDelayMs = &ms
			}
		}

		st.Chain = chain{
			Block:          asInt(metric(samples, "blockNum_int")),
			Slot:           slot,
			Epoch:          asInt(metric(samples, "epoch_int")),
			SlotInEpoch:    asInt(metric(samples, "slotInEpoch_int")),
			Density:        metric(samples, "density_real"),
			TxsMempool:     asInt(metric(samples, "txsInMempool_int")),
			SyncProgress:   syncPct,
			TipAgeSec:      tipAge,
			BlockDelayMs:   blockDelayMs,
			BlockDelayCdf1: metric(samples, "blockfetchclient_blockdelay_cdfOne"),
			LateBlocks:     asInt(metric(samples, "blockfetchclient_lateblocks")),
		}
		st.Peers = peers{
			Hot:      asInt(metric(samples, "peerSelection_Hot")),
			Warm:     asInt(metric(samples, "peerSelection_Warm")),
			Cold:     asInt(metric(samples, "peerSelection_Cold")),
			Inbound:  asInt(metricAny(samples, "connectionManager_inboundConns", "connectionManager_incomingConns")),
			Outbound: asInt(metricAny(samples, "connectionManager_outboundConns", "connectionManager_outgoingConns")),
			Duplex:   asInt(metricAny(samples, "connectionManager_duplexConns", "connectionManager_fullDuplexConns")),
		}
		st.MemoryBytes = asInt(metricAny(samples, "mem_resident_int", "rts_gc_current_bytes_used", "rts_gc_max_bytes_used"))
		st.NodeUptimeSec = asInt(metric(samples, "nodeStartTime_int"))

		switch {
		case reloadPend:
			st.State = "reloading"
		case st.Chain.Slot == nil && st.Chain.Block == nil:
			st.State = "bootstrapping"
			st.Notes = append(st.Notes, "metrics endpoint is up but chain metrics are not reported yet")
		case st.Chain.Slot != nil && *st.Chain.Slot == 0 && (st.Chain.Block == nil || *st.Chain.Block == 0):
			st.State = "bootstrapping"
		default:
			if st.Peers.Hot != nil && *st.Peers.Hot > 0 {
				if st.Chain.SyncProgress != nil && *st.Chain.SyncProgress < 99.5 {
					st.State = "syncing"
				} else {
					st.State = "synced"
				}
			} else {
				st.State = "syncing"
			}
		}
	}
	st.EKGReachable = s.ekgReachable(ctx)

	s.mu.Lock()
	cp := st
	s.cached, s.cachedAt = &cp, time.Now()
	s.mu.Unlock()
	return st
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

type settingsPatch struct {
	InboundP2P  *bool    `json:"inbound_p2p"`
	RelayLabel  *string  `json:"relay_label"`
	RelayRegion *string  `json:"relay_region"`
	RelayLat    *float64 `json:"relay_lat"`
	RelayLon    *float64 `json:"relay_lon"`
}

func (s *server) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	s.settingsMu.Lock()
	st := s.loadSettings()
	resp := s.buildSettingsResponse(st)
	s.settingsMu.Unlock()
	writeJSON(w, http.StatusOK, resp)
}

func (s *server) handlePostSettings(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 16*1024))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read request body"})
		return
	}
	var patch settingsPatch
	if err := json.Unmarshal(body, &patch); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return
	}

	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()

	cur := s.loadSettings()
	prevInbound := cur.InboundP2P

	if patch.InboundP2P != nil {
		cur.InboundP2P = *patch.InboundP2P
	}
	if patch.RelayLabel != nil {
		lbl := strings.TrimSpace(*patch.RelayLabel)
		if len(lbl) > 48 {
			lbl = lbl[:48]
		}
		if lbl != "" {
			cur.RelayLabel = lbl
		}
	}
	if patch.RelayRegion != nil {
		reg := strings.TrimSpace(*patch.RelayRegion)
		if len(reg) > 48 {
			reg = reg[:48]
		}
		if reg != "" {
			cur.RelayRegion = reg
		}
	}
	if patch.RelayLat != nil {
		if math.IsNaN(*patch.RelayLat) || *patch.RelayLat < -90 || *patch.RelayLat > 90 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "relay_lat must be between -90 and 90"})
			return
		}
		cur.RelayLat = math.Round(*patch.RelayLat*10000) / 10000
	}
	if patch.RelayLon != nil {
		if math.IsNaN(*patch.RelayLon) || *patch.RelayLon < -180 || *patch.RelayLon > 180 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "relay_lon must be between -180 and 180"})
			return
		}
		cur.RelayLon = math.Round(*patch.RelayLon*10000) / 10000
	}
	cur.UpdatedAt = time.Now().UTC().Format(time.RFC3339)

	enc, err := json.MarshalIndent(cur, "", "  ")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "encode settings failed"})
		return
	}
	enc = append(enc, '\n')
	if err := atomicWriteFile(s.settingsPath(), enc, 0o644); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save settings: " + err.Error()})
		return
	}

	// Trigger graceful cardano-node reload when Inbound P2P mode changed
	if cur.InboundP2P != prevInbound {
		_ = atomicWriteFile(s.reloadMarkerPath(), []byte(cur.UpdatedAt+"\n"), 0o644)
	}
	s.invalidateCache()

	writeJSON(w, http.StatusOK, s.buildSettingsResponse(cur))
}

func (s *server) routes() http.Handler {
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		log.Fatal(err)
	}
	serveFile := func(name, cache string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			b, err := fs.ReadFile(sub, name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
				w.Header().Set("Content-Type", ct)
			}
			w.Header().Set("Cache-Control", cache)
			_, _ = w.Write(b)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":           "ok",
			"dashboardVersion": dashboardVersion,
			"uptimeSeconds":    int64(time.Since(startedAt).Seconds()),
		})
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), s.cfg.timeout+2*time.Second)
		defer cancel()
		writeJSON(w, http.StatusOK, s.status(ctx))
	})
	mux.HandleFunc("GET /api/blocks", func(w http.ResponseWriter, r *http.Request) {
		if s.blockFlow == nil {
			writeJSON(w, http.StatusOK, NewBlockFlowService(s.cfg.socketPath, s.cfg.networkMagic, s.cfg.blockFlowDemo).Snapshot())
			return
		}
		writeJSON(w, http.StatusOK, s.blockFlow.Snapshot())
	})
	mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	mux.HandleFunc("POST /api/settings", s.handlePostSettings)
	mux.HandleFunc("GET /{$}", serveFile("index.html", "no-store"))
	mux.HandleFunc("GET /favicon.svg", serveFile("brand/idefy-favicon.svg", "public, max-age=86400"))
	mux.HandleFunc("GET /favicon.ico", serveFile("brand/idefy-favicon.svg", "public, max-age=86400"))
	mux.HandleFunc("GET /assets/", func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(r.URL.Path, "/assets/")
		if rel == "" || strings.Contains(rel, "..") || !(strings.HasPrefix(rel, "fonts/") || strings.HasPrefix(rel, "brand/") || strings.HasPrefix(rel, "vendor/")) {
			http.NotFound(w, r)
			return
		}
		serveFile(rel, "public, max-age=86400")(w, r)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'")
		mux.ServeHTTP(w, r)
	})
}

func main() {
	cfg := loadConfig()
	bf := NewBlockFlowService(cfg.socketPath, cfg.networkMagic, cfg.blockFlowDemo)
	bf.Start(context.Background())
	s := &server{cfg: cfg, client: &http.Client{Timeout: cfg.timeout}, blockFlow: bf}
	srv := &http.Server{
		Addr:              ":" + cfg.port,
		Handler:           s.routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("idefy cardano relay dashboard %s listening on :%s (metrics=%s ekg=%s network=%s dataDir=%s)", dashboardVersion, cfg.port, cfg.metricsURL, cfg.ekgAddr, cfg.network, cfg.dataDir)
	log.Fatal(srv.ListenAndServe())
}
