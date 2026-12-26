// IDEFY Cardano Node Relay - status dashboard (v0.4.2).
// Powered by Amaru (Rust). Same Concept 4 chrome as idefy-cardano-relay:
// Sovereign Earth globe + P2P Orbit, 100% offline GeoIP, live kernel TCP
// peer sockets via NETLINK_SOCK_DIAG (zero fake peers), Amaru JSON logs,
// and a TCP probe.
package main

import (
	"context"
	"embed"
	"encoding/json"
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
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed all:web
var webFS embed.FS

const dashboardVersion = "0.4.2"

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
	network     string
	amaruVer    string
	imageTag    string
	imageDigest string
	dashVer     string
	dataDir     string
	dashDataDir string
	peersPath   string
	listenPort  int
	p2pAddr     string
	hostP2P     int
	budgetGB    float64
	httpTimeout time.Duration
}

func loadConfig() config {
	hostPort, err := strconv.Atoi(envOr("HOST_P2P_PORT", "30002"))
	if err != nil || hostPort <= 0 || hostPort > 65535 {
		hostPort = 30002
	}
	listenPort, err := strconv.Atoi(envOr("NODE_P2P_LISTEN_PORT", "3001"))
	if err != nil || listenPort <= 0 || listenPort > 65535 {
		listenPort = 3001
	}
	b, err := strconv.ParseFloat(envOr("DISK_BUDGET_GB", "30"), 64)
	if err != nil || b <= 0 {
		b = 30
	}
	dataDir := envOr("AMARU_DATA_DIR", "/amaru-data")
	return config{
		port:        envOr("PORT", "3204"),
		network:     strings.ToLower(envOr("CARDANO_NETWORK", "mainnet")),
		amaruVer:    envOr("AMARU_VERSION", "10.11.20261224"),
		imageTag:    envOr("AMARU_IMAGE_TAG", "v10.11.20261224"),
		imageDigest: envOr("AMARU_IMAGE_DIGEST", ""),
		dashVer:     envOr("DASHBOARD_VERSION", dashboardVersion),
		dataDir:     dataDir,
		dashDataDir: envOr("DASHBOARD_DATA_DIR", ""),
		peersPath:   envOr("PEERS_SNAPSHOT_PATH", filepath.Join(dataDir, "peers-snapshot.json")),
		listenPort:  listenPort,
		p2pAddr:     envOr("NODE_P2P_ADDR", "node:3001"),
		hostP2P:     hostPort,
		budgetGB:    b,
		httpTimeout: 2 * time.Second,
	}
}

type relaySettings struct {
	RelayLabel  string  `json:"relay_label"`
	RelayRegion string  `json:"relay_region"`
	RelayLat    float64 `json:"relay_lat"`
	RelayLon    float64 `json:"relay_lon"`
	UpdatedAt   string  `json:"updated_at,omitempty"`
}

func defaultRelaySettings() relaySettings {
	return relaySettings{
		RelayLabel:  "YOUR RELAY",
		RelayRegion: "Local Relay",
		RelayLat:    33.45,
		RelayLon:    -112.07,
	}
}

type nodeInfoFile struct {
	Network         string `json:"network"`
	AmaruBinVersion string `json:"amaru_bin_version"`
	ImageTag        string `json:"image_tag"`
	ImageDigest     string `json:"image_digest"`
	Phase           string `json:"phase"`
	WrittenAt       string `json:"written_at"`
}

type networkBadge struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Kind    string `json:"kind"` // mainnet | testnet
	Warning string `json:"warning,omitempty"`
}

type tipInfo struct {
	Slot          *int64 `json:"slot"`
	Height        *int64 `json:"height"`
	Epoch         *int64 `json:"epoch"`
	AdoptKind     string `json:"adopt_kind,omitempty"`
	ObservedAt    string `json:"observed_at,omitempty"`
	AgeSeconds    *int64 `json:"age_seconds"`
	Source        string `json:"source"`
	Message       string `json:"message,omitempty"`
	LogTarget     string `json:"log_target,omitempty"`
	Unavailable   bool   `json:"unavailable"`
	UnavailReason string `json:"unavailable_reason,omitempty"`
}

type p2pInfo struct {
	ListenAddr     string `json:"listen_addr"`
	HostPort       int    `json:"host_port"`
	Reachable      bool   `json:"reachable"`
	ProbeError     string `json:"probe_error,omitempty"`
	ProbedAt       string `json:"probed_at"`
	Inbound        *int64 `json:"inbound,omitempty"`
	Outbound       *int64 `json:"outbound,omitempty"`
	PeerNote       string `json:"peer_note"`
	SharingDefault string `json:"sharing_default"`
	Source         string `json:"source,omitempty"`
}

type capabilityInfo struct {
	RelayP2P          bool   `json:"relay_p2p"`
	BlockProducer     bool   `json:"block_producer"`
	NodeSocket        bool   `json:"node_socket"`
	SubmitAPI         bool   `json:"submit_api"`
	Summary           string `json:"summary"`
	BlockProducerNote string `json:"block_producer_note"`
	NodeSocketNote    string `json:"node_socket_note"`
}

type status struct {
	App              string         `json:"app"`
	DashboardVersion string         `json:"dashboard_version"`
	Engine           string         `json:"engine"`
	Network          networkBadge   `json:"network"`
	State            string         `json:"state"`
	StateDetail      string         `json:"state_detail"`
	StateLabel       string         `json:"state_label"`
	Image            string         `json:"image"`
	ImageDigest      string         `json:"image_digest,omitempty"`
	AmaruVersion     string         `json:"amaru_version"`
	AmaruBinVersion  string         `json:"amaru_bin_version,omitempty"`
	UptimeSeconds    int64          `json:"dashboard_uptime_seconds"`
	NodeUptimeSec    int64          `json:"uptime_seconds"`
	GeneratedAt      string         `json:"generated_at"`
	NodePhase        string         `json:"node_phase,omitempty"`
	Bootstrap        bootstrapInfo  `json:"bootstrap"`
	Tip              tipInfo        `json:"tip"`
	RecentBlocks     []adoptedBlock `json:"recent_blocks"`
	P2P              p2pInfo        `json:"p2p"`
	Disk             diskInfo       `json:"disk"`
	Capabilities     capabilityInfo `json:"capabilities"`
	RecentLogLines   []string       `json:"recent_log_lines"`
	Notes            []string       `json:"notes"`
	Relay            relayLoc       `json:"relay"`
	PeerList         []peerEntry    `json:"peerList"`
	Peers            peersSummary   `json:"peers"`
	MedianRttMs      *float64       `json:"medianRttMs"`
	SocketOutbound   int            `json:"socketOutbound"`
	SocketInbound    int            `json:"socketInbound"`
	UnknownPeers     int            `json:"unknownPeers"`
	PeersSnapshotAge *int64         `json:"peersSnapshotAgeSeconds"`
	PeersSource      string         `json:"peersSource,omitempty"`
}

type server struct {
	cfg        config
	disk       *diskCache
	logs       *logTailer
	mu         sync.Mutex
	p2pAt      time.Time
	p2pOK      bool
	p2pErr     string
	settingsMu sync.Mutex
}

func (s *server) readNodeInfo() nodeInfoFile {
	var info nodeInfoFile
	b, err := os.ReadFile(filepath.Join(s.cfg.dataDir, ".idefy-node-info.json"))
	if err != nil {
		return info
	}
	_ = json.Unmarshal(b, &info)
	return info
}

func (s *server) probeP2P() (bool, string) {
	s.mu.Lock()
	if time.Since(s.p2pAt) < 3*time.Second && !s.p2pAt.IsZero() {
		ok, err := s.p2pOK, s.p2pErr
		s.mu.Unlock()
		return ok, err
	}
	s.mu.Unlock()

	d := net.Dialer{Timeout: 1500 * time.Millisecond}
	c, err := d.Dial("tcp", s.cfg.p2pAddr)
	ok := err == nil
	msg := ""
	if err != nil {
		msg = err.Error()
	} else {
		_ = c.Close()
	}
	s.mu.Lock()
	s.p2pAt = time.Now()
	s.p2pOK = ok
	s.p2pErr = msg
	s.mu.Unlock()
	return ok, msg
}

func badgeFor(network string) networkBadge {
	n := strings.ToLower(strings.TrimSpace(network))
	switch n {
	case "mainnet", "main":
		return networkBadge{ID: "mainnet", Label: "MAINNET", Kind: "mainnet"}
	case "preprod":
		return networkBadge{
			ID:      "preprod",
			Label:   "PREPROD (Testnet — Not Mainnet)",
			Kind:    "testnet",
			Warning: "This node is on Cardano Preprod, a public test network. It is not Mainnet.",
		}
	case "preview":
		return networkBadge{
			ID:      "preview",
			Label:   "PREVIEW (Testnet — Not Mainnet)",
			Kind:    "testnet",
			Warning: "This node is on Cardano Preview, a public test network. It is not Mainnet.",
		}
	default:
		if n == "" {
			n = "unknown"
		}
		return networkBadge{
			ID:      n,
			Label:   strings.ToUpper(n) + " (Not Mainnet)",
			Kind:    "testnet",
			Warning: "Network is not Mainnet.",
		}
	}
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func (s *server) buildStatus() status {
	info := s.readNodeInfo()
	networkID := s.cfg.network
	if strings.TrimSpace(info.Network) != "" {
		networkID = info.Network
	}
	badge := badgeFor(networkID)

	marker := exists(filepath.Join(s.cfg.dataDir, ".idefy-bootstrap-complete"))
	ready := exists(filepath.Join(s.cfg.dataDir, ".idefy-run-ready"))
	boot := readBootstrap(s.cfg.dataDir, marker, info.Phase)

	tip := s.logs.tip()
	recent := s.logs.recent()
	p2pOK, p2pErr := s.probeP2P()
	disk := s.disk.snapshot()
	rset := s.loadSettings()
	snap := loadPeerSnapshot(s.cfg.peersPath, s.cfg.listenPort)
	fromLogs := enrichLogPeers(s.logs.peers())
	roles := enrichLogPeers(s.logs.handshakeRoles())
	live := collectNetlinkRTT()
	bundle := pickPeerBundle(live, snap, fromLogs, roles)

	amaruVer := s.cfg.amaruVer
	binVer := strings.TrimSpace(info.AmaruBinVersion)
	imageTag := s.cfg.imageTag
	if strings.TrimSpace(info.ImageTag) != "" {
		imageTag = info.ImageTag
	}
	digest := s.cfg.imageDigest
	if strings.TrimSpace(info.ImageDigest) != "" {
		digest = info.ImageDigest
	}

	state := "starting"
	detail := "Waiting for the node to write its first files."
	label := "Starting"
	switch {
	case info.Phase == "bootstrap_failed":
		state = "bootstrap_failed"
		label = "Bootstrap failed"
		detail = "The first-run snapshot download did not finish. Open Settings → Logs for details; the node will retry on the next start."
	case boot.InProgress:
		state = "bootstrapping"
		label = "Starting up"
		detail = "First start: downloading a snapshot of the chain so this node can catch up faster. Later restarts skip this step."
	case !marker && !boot.Complete:
		state = "waiting"
		label = "Waiting"
		detail = "The node has not finished its first-run setup yet."
	case !p2pOK && ready:
		state = "unreachable"
		label = "Starting"
		detail = "Setup finished, but the node is not accepting peer connections yet."
	case tip.Slot != nil && tip.AgeSeconds != nil && *tip.AgeSeconds <= 90:
		state = "live"
		label = "Synced"
		detail = "This node is following the chain. A new block was adopted recently."
	case tip.Slot != nil:
		state = "syncing"
		label = "Catching up"
		detail = "The node is running and adopting blocks, but the latest block is a couple of minutes old — it may still be catching up."
	default:
		state = "running"
		label = "Running"
		detail = "The node is running. The first block has not been observed yet."
	}

	inFromLogs := s.logs.inbound()
	outFromLogs := s.logs.outbound()
	inVal, outVal := inFromLogs, outFromLogs
	if len(bundle.List) > 0 || bundle.Source != "" {
		inVal = ptrInt64(bundle.In)
		outVal = ptrInt64(bundle.Out)
	}

	p2p := p2pInfo{
		ListenAddr:     "0.0.0.0:3001",
		HostPort:       s.cfg.hostP2P,
		Reachable:      p2pOK,
		ProbeError:     p2pErr,
		ProbedAt:       time.Now().UTC().Format(time.RFC3339),
		Inbound:        inVal,
		Outbound:       outVal,
		PeerNote:       bundle.Note,
		SharingDefault: "Outgoing connections work automatically without router changes. Incoming connections need TCP 3001 forwarded to your Umbrel on port 30002.",
		Source:         bundle.Source,
	}
	if p2p.PeerNote == "" {
		p2p.PeerNote = "Connected peers are live sockets. Outgoing vs incoming uses the handshake role, not the local port."
	}

	notes := []string{
		"Empty fields mean the value has not been observed yet, not zero.",
		"Peer pins on the globe are real remote addresses. Latency is kernel TCP RTT when NETLINK_SOCK_DIAG can see the node's sockets.",
		"This is a pure P2P relay — not a stake pool, and it holds no signing keys.",
	}

	unknownPeers := 0
	for _, p := range bundle.List {
		if p.Direction != "in" && p.Direction != "out" {
			unknownPeers++
		}
	}

	nodeUptime := int64(time.Since(startedAt).Seconds())
	if ts, err := time.Parse(time.RFC3339, strings.TrimSpace(info.WrittenAt)); err == nil && !ts.IsZero() {
		u := int64(time.Since(ts).Seconds())
		if u >= 0 {
			nodeUptime = u
		}
	}

	hot := ptrInt64(len(bundle.List))
	peers := peersSummary{
		Hot:      hot,
		Warm:     ptrInt64(0),
		Cold:     ptrInt64(0),
		Inbound:  inVal,
		Outbound: outVal,
	}

	return status{
		App:              "idefy-amaru-relay",
		DashboardVersion: s.cfg.dashVer,
		Engine:           "PRAGMA Amaru",
		Network:          badge,
		State:            state,
		StateDetail:      detail,
		StateLabel:       label,
		Image:            "ghcr.io/pragma-org/amaru:" + imageTag,
		ImageDigest:      digest,
		AmaruVersion:     amaruVer,
		AmaruBinVersion:  binVer,
		UptimeSeconds:    int64(time.Since(startedAt).Seconds()),
		NodeUptimeSec:    nodeUptime,
		GeneratedAt:      time.Now().UTC().Format(time.RFC3339),
		NodePhase:        info.Phase,
		Bootstrap:        boot,
		Tip:              tip,
		RecentBlocks:     s.logs.blocks(),
		P2P:              p2p,
		Disk:             disk,
		Capabilities: capabilityInfo{
			RelayP2P:          true,
			BlockProducer:     false,
			NodeSocket:        false,
			SubmitAPI:         false,
			Summary:           "Pure P2P relay — not a stake pool, no signing keys.",
			BlockProducerNote: "This app does not produce blocks and does not store pool signing keys.",
			NodeSocketNote:    "A local node.socket for other Cardano tools is not shipped by Amaru yet.",
		},
		RecentLogLines: recent,
		Notes:          notes,
		Relay: relayLoc{
			Label:  rset.RelayLabel,
			Region: rset.RelayRegion,
			Lat:    rset.RelayLat,
			Lon:    rset.RelayLon,
		},
		PeerList:         bundle.List,
		Peers:            peers,
		MedianRttMs:      bundle.Median,
		SocketOutbound:   bundle.Out,
		SocketInbound:    bundle.In,
		UnknownPeers:     unknownPeers,
		PeersSnapshotAge: bundle.AgeSec,
		PeersSource:      bundle.Source,
	}
}

func (s *server) settingsPath() string {
	dir := strings.TrimSpace(s.cfg.dashDataDir)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "relay-settings.json")
}

func (s *server) loadSettings() relaySettings {
	def := defaultRelaySettings()
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	path := s.settingsPath()
	if path == "" {
		return def
	}
	b, err := os.ReadFile(path)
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

type settingsPatch struct {
	RelayLabel  *string  `json:"relay_label"`
	RelayRegion *string  `json:"relay_region"`
	RelayLat    *float64 `json:"relay_lat"`
	RelayLon    *float64 `json:"relay_lon"`
}

func (s *server) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	st := s.loadSettings()
	writeJSON(w, http.StatusOK, map[string]any{
		"relay_label":   st.RelayLabel,
		"relay_region":  st.RelayRegion,
		"relay_lat":     st.RelayLat,
		"relay_lon":     st.RelayLon,
		"host_p2p_port": s.cfg.hostP2P,
		"listen_port":   s.cfg.listenPort,
		"writable":      s.settingsPath() != "",
		"updated_at":    st.UpdatedAt,
	})
}

func (s *server) handlePostSettings(w http.ResponseWriter, r *http.Request) {
	path := s.settingsPath()
	if path == "" {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "DASHBOARD_DATA_DIR is not mounted; beacon location cannot be saved"})
		return
	}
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

	cur := defaultRelaySettings()
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &cur)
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
	raw, err := json.MarshalIndent(cur, "", "  ")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "encode failed"})
		return
	}
	if err := atomicWriteFile(path, raw, 0o644); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "write failed: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"relay_label":  cur.RelayLabel,
		"relay_region": cur.RelayRegion,
		"relay_lat":    cur.RelayLat,
		"relay_lon":    cur.RelayLon,
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func main() {
	cfg := loadConfig()
	s := &server{
		cfg:  cfg,
		disk: newDiskCache(cfg.dataDir, cfg.budgetGB),
		logs: newLogTailer(filepath.Join(cfg.dataDir, "logs", "amaru.ndjson")),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.logs.loop(ctx)

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		st := s.buildStatus()
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"appVersion": st.DashboardVersion,
			"network":    st.Network.ID,
			"state":      st.State,
		})
	})
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.buildStatus())
	})
	mux.HandleFunc("/api/settings", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			s.handleGetSettings(w, r)
		case http.MethodPost:
			s.handlePostSettings(w, r)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	mux.HandleFunc("/api/logs", s.handleGetLogs)
	mux.HandleFunc("/api/diagnostics", s.handleGetDiagnostics)

	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		log.Fatalf("embed web fs: %v", err)
	}
	fileServer := http.FileServer(http.FS(sub))
	mux.Handle("/", fileServer)

	srv := &http.Server{
		Addr:              ":" + cfg.port,
		Handler:           withIndexFallback(mux, sub),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("IDEFY Cardano Node Relay dashboard v%s listening on :%s (dataDir=%s network=%s)", cfg.dashVer, cfg.port, cfg.dataDir, cfg.network)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("listen: %v", err)
	}
}

// Serve index.html for the app root even if a proxy strips the path.
func withIndexFallback(next http.Handler, web fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "" {
			next.ServeHTTP(w, r)
			return
		}
		clean := path.Clean(strings.TrimPrefix(r.URL.Path, "/"))
		if _, err := fs.Stat(web, clean); err != nil {
			if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/healthz" {
				next.ServeHTTP(w, r)
				return
			}
			r = r.Clone(r.Context())
			r.URL.Path = "/"
		}
		next.ServeHTTP(w, r)
	})
}
