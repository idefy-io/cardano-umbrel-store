// IDEFY Cardano Node Relay - status dashboard (v0.2.0).
// Powered by Amaru (Rust). Same Concept 4 chrome as idefy-cardano-relay.
// Zero-dependency Go HTTP server: static UI, embedded brand assets and fonts,
// /api/status JSON from real Amaru files + a TCP probe. No mock telemetry.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"log"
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
	network     string
	amaruVer    string
	imageTag    string
	imageDigest string
	dashVer     string
	dataDir     string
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
	b, err := strconv.ParseFloat(envOr("DISK_BUDGET_GB", "30"), 64)
	if err != nil || b <= 0 {
		b = 30
	}
	return config{
		port:        envOr("PORT", "3204"),
		network:     strings.ToLower(envOr("CARDANO_NETWORK", "mainnet")),
		amaruVer:    envOr("AMARU_VERSION", "10.11.20261224"),
		imageTag:    envOr("AMARU_IMAGE_TAG", "v10.11.20261224"),
		imageDigest: envOr("AMARU_IMAGE_DIGEST", ""),
		dashVer:     envOr("DASHBOARD_VERSION", dashboardVersion),
		dataDir:     envOr("AMARU_DATA_DIR", "/amaru-data"),
		p2pAddr:     envOr("NODE_P2P_ADDR", "node:3001"),
		hostP2P:     hostPort,
		budgetGB:    b,
		httpTimeout: 2 * time.Second,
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
	Image            string         `json:"image"`
	ImageDigest      string         `json:"image_digest,omitempty"`
	AmaruVersion     string         `json:"amaru_version"`
	AmaruBinVersion  string         `json:"amaru_bin_version,omitempty"`
	UptimeSeconds    int64          `json:"dashboard_uptime_seconds"`
	GeneratedAt      string         `json:"generated_at"`
	NodePhase        string         `json:"node_phase,omitempty"`
	Bootstrap        bootstrapInfo  `json:"bootstrap"`
	Tip              tipInfo        `json:"tip"`
	P2P              p2pInfo        `json:"p2p"`
	Disk             diskInfo       `json:"disk"`
	Capabilities     capabilityInfo `json:"capabilities"`
	RecentLogLines   []string       `json:"recent_log_lines"`
	Notes            []string       `json:"notes"`
}

type server struct {
	cfg    config
	disk   *diskCache
	logs   *logTailer
	mu     sync.Mutex
	p2pAt  time.Time
	p2pOK  bool
	p2pErr string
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
	detail := "Waiting for Amaru files on the data volume."
	switch {
	case info.Phase == "bootstrap_failed":
		state = "bootstrap_failed"
		detail = "Mithril bootstrap exited with an error. See the bootstrap log."
	case boot.InProgress:
		state = "bootstrapping"
		detail = "First boot: downloading and importing Mithril-derived snapshots. This is skipped on later restarts."
	case !marker && !boot.Complete:
		state = "waiting"
		detail = "No bootstrap marker and no chain/ledger store yet."
	case !p2pOK && ready:
		state = "unreachable"
		detail = "Bootstrap finished but the node-to-node port is not accepting connections yet."
	case tip.Slot != nil && tip.AgeSeconds != nil && *tip.AgeSeconds <= 90:
		state = "live"
		detail = "Tip updates are arriving in Amaru logs (within ~90s of the last adopted block)."
	case tip.Slot != nil:
		state = "syncing"
		detail = "Amaru is running and adopting blocks; the last observed tip is older than ~90s, so catch-up may still be in progress."
	default:
		state = "running"
		detail = "Amaru is running. No tip line has been observed in JSON logs yet — the dashboard will not invent one."
	}

	p2p := p2pInfo{
		ListenAddr:     "0.0.0.0:3001",
		HostPort:       s.cfg.hostP2P,
		Reachable:      p2pOK,
		ProbeError:     p2pErr,
		ProbedAt:       time.Now().UTC().Format(time.RFC3339),
		Inbound:        s.logs.inbound(),
		Outbound:       s.logs.outbound(),
		SharingDefault: "Amaru peer-sharing defaults to on (AMARU_PEERS_SHARING=true).",
	}
	if p2p.Inbound == nil && p2p.Outbound == nil {
		p2p.PeerNote = "Amaru does not expose a peer-count HTTP API in this release. This card reports a TCP probe of the P2P port only, plus any inbound/outbound counts that appear in JSON logs."
	} else {
		p2p.PeerNote = "Peer counts below were read from Amaru JSON logs. They are omitted when the logs do not include them."
	}

	notes := []string{
		"Telemetry is read from the Amaru data volume and a TCP probe of node:3001. Empty fields mean the value has not been observed, not zero.",
		"RAM for the Amaru process is not published on an HTTP endpoint in this release, so it is not shown.",
		"OpenTelemetry/Prometheus scraping is off in this app (no collector sidecar). Enable AMARU_LOG_OTLP later if you add a collector.",
	}

	return status{
		App:              "idefy-amaru-relay",
		DashboardVersion: s.cfg.dashVer,
		Engine:           "PRAGMA Amaru",
		Network:          badge,
		State:            state,
		StateDetail:      detail,
		Image:            "ghcr.io/pragma-org/amaru:" + imageTag,
		ImageDigest:      digest,
		AmaruVersion:     amaruVer,
		AmaruBinVersion:  binVer,
		UptimeSeconds:    int64(time.Since(startedAt).Seconds()),
		GeneratedAt:      time.Now().UTC().Format(time.RFC3339),
		NodePhase:        info.Phase,
		Bootstrap:        boot,
		Tip:              tip,
		P2P:              p2p,
		Disk:             disk,
		Capabilities: capabilityInfo{
			RelayP2P:          true,
			BlockProducer:     false,
			NodeSocket:        false,
			SubmitAPI:         false,
			Summary:           "Pure P2P Cardano relay. Not a stake pool. No signing keys on this box.",
			BlockProducerNote: "Amaru can forge when given KES, VRF, and an operational certificate. This Umbrel app does not mount those keys. Block production will be offered here only if a later store revision opts into it.",
			NodeSocketNote:    "Node-to-Client node.socket is not shipped in Amaru v" + amaruVer + ". When Amaru exposes it, a later store revision will mount it under data/amaru.",
		},
		RecentLogLines: recent,
		Notes:          notes,
	}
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
