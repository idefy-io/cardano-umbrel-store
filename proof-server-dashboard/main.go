// IDEFY Midnight Proof Server - status dashboard (v0.1.2).
// Calm Bitcoin Node / Bassin-style chrome matching amaru-dashboard v0.4.0:
// Concept 4 palette, single-column Home, tabbed Settings, live /ready probe.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

//go:embed all:web
var webFS embed.FS

const dashboardVersion = "0.1.2"

var startedAt = time.Now()

func init() {
	_ = mime.AddExtensionType(".woff2", "font/woff2")
	_ = mime.AddExtensionType(".svg", "image/svg+xml")
}

func envOr(k, d string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return d
}

type config struct {
	port        string
	dashVer     string
	serverURL   string
	imageTag    string
	imageDigest string
	psVersion   string
	zkParamsDir string
	hostPort    int
	lanHost     string
	ledger      int
	httpTimeout time.Duration
}

func loadConfig() config {
	hostPort, err := strconv.Atoi(envOr("HOST_PROOF_PORT", "6300"))
	if err != nil || hostPort <= 0 || hostPort > 65535 {
		hostPort = 6300
	}
	ledger, err := strconv.Atoi(envOr("LEDGER", "9"))
	if err != nil || ledger <= 0 {
		ledger = 9
	}
	return config{
		port:        envOr("PORT", "3205"),
		dashVer:     envOr("DASHBOARD_VERSION", dashboardVersion),
		serverURL:   envOr("PROOF_SERVER_URL", "http://proof-server:6300"),
		imageTag:    envOr("PROOF_SERVER_IMAGE_TAG", "9.0.2"),
		imageDigest: envOr("PROOF_SERVER_IMAGE_DIGEST", ""),
		psVersion:   envOr("PROOF_SERVER_VERSION", "9.0.2"),
		zkParamsDir: envOr("ZK_PARAMS_DIR", "/var/cache/midnight/zk-params"),
		hostPort:    hostPort,
		lanHost:     envOr("LAN_HOST", "umbrel.local"),
		ledger:      ledger,
		httpTimeout: 2 * time.Second,
	}
}

type endpointsInfo struct {
	HostPort          int    `json:"host_port"`
	LANURL            string `json:"lan_url"`
	MidnightJSSnippet string `json:"midnight_js_snippet"`
	HealthCurl        string `json:"health_curl"`
	LaceTunnel        string `json:"lace_tunnel"`
	LaceNetsh         string `json:"lace_netsh"`
}

func (c config) endpoints() endpointsInfo {
	port := strconv.Itoa(c.hostPort)
	lan := "http://" + c.lanHost + ":" + port
	return endpointsInfo{
		HostPort:          c.hostPort,
		LANURL:            lan,
		MidnightJSSnippet: "httpClientProofProvider('" + lan + "', zkConfigProvider)",
		HealthCurl:        "curl " + lan + "/ready",
		LaceTunnel:        "ssh -N -L " + port + ":localhost:" + port + " umbrel@" + c.lanHost,
		LaceNetsh:         "netsh interface portproxy add v4tov4 listenaddress=127.0.0.1 listenport=" + port + " connectaddress=" + c.lanHost + " connectport=" + port,
	}
}

type status struct {
	App                string        `json:"app"`
	DashboardVersion   string        `json:"dashboard_version"`
	ProofServerVersion string        `json:"proof_server_version"`
	Image              string        `json:"image"`
	ImageDigest        string        `json:"image_digest,omitempty"`
	Ledger             int           `json:"ledger"`
	State              string        `json:"state"`
	StateLabel         string        `json:"state_label"`
	StateDetail        string        `json:"state_detail"`
	StatusLine         string        `json:"status_line"`
	Pill               string        `json:"pill"`
	UptimeSeconds      int64         `json:"uptime_seconds"`
	DashboardUptimeSec int64         `json:"dashboard_uptime_seconds"`
	GeneratedAt        string        `json:"generated_at"`
	Reachable          bool          `json:"reachable"`
	Busy               bool          `json:"busy"`
	JobQueueFull       bool          `json:"job_queue_full"`
	LatencyMS          *int64        `json:"latency_ms"`
	Health             healthPayload `json:"health"`
	Ready              readyPayload  `json:"ready"`
	ReadyHTTP          int           `json:"ready_http_status"`
	HealthHTTP         int           `json:"health_http_status"`
	ProofVersions      []string      `json:"proof_versions"`
	ZKParams           diskInfo      `json:"zk_params"`
	Endpoints          endpointsInfo `json:"endpoints"`
	Samples            []probeSample `json:"samples"`
	RecentLogLines     []string      `json:"recent_log_lines"`
	Warming            bool          `json:"warming"`
	Notes              []string      `json:"notes"`
}

type server struct {
	cfg  config
	disk *diskCache
	prob *prober
}

func (s *server) buildStatus() status {
	pr := s.prob.snapshot()
	disk := s.disk.snapshot()
	up := int64(time.Since(startedAt).Seconds())
	if up < 0 {
		up = 0
	}

	observedVer := strings.TrimSpace(pr.Version)
	if observedVer == "" {
		observedVer = s.cfg.psVersion
	}

	state := "starting"
	label := "Starting"
	detail := "Waiting for the proof server to answer."
	warming := false
	switch {
	case pr.Busy || pr.JobQueueFull:
		state = "busy"
		label = "Busy"
		detail = "The worker queue is full (JobQueueFull). New proof requests get HTTP 429 until a slot frees."
	case pr.Reachable && pr.ReadyHTTP == http.StatusOK:
		state = "ready"
		label = "Ready"
		detail = "Ready for proofs."
	case !pr.Reachable:
		state = "starting"
		label = "Starting"
		emptyCache := disk.Available && (disk.UsedBytes == nil || *disk.UsedBytes == 0)
		if emptyCache {
			warming = true
			detail = "Downloading ZK parameters on first start…"
		} else {
			detail = "The proof server is not answering yet."
		}
	default:
		state = "starting"
		label = "Starting"
		detail = "The proof server is up but not ready for new proofs yet."
	}

	pill := label + " · Ledger " + strconv.Itoa(s.cfg.ledger)
	if state == "busy" {
		pill = "Busy"
	}
	if state == "starting" {
		pill = "Starting"
	}

	statusLine := "Running for " + formatDuration(up) + " · Proof Server " + observedVer
	switch state {
	case "ready":
		statusLine += " · Ready for proofs"
	case "busy":
		statusLine += " · Worker queue full"
	default:
		if warming {
			statusLine = "Downloading ZK parameters on first start…"
		} else {
			statusLine += " · " + detail
		}
	}

	versions := pr.ProofVersions
	if versions == nil {
		versions = []string{}
	}
	logs := pr.RecentLogLines
	if logs == nil {
		logs = []string{}
	}

	notes := []string{
		"The proof server has no built-in authentication or TLS. Keep it on your home LAN or Tailscale—never port-forward port 6300 to the public internet.",
		"Midnight.js, headless scripts, and home-lab clients connect directly to the LAN HTTP endpoint.",
		"Lace Local mode hardcodes http://localhost:6300 and needs a local bridge (SSH tunnel recommended, or Windows netsh on a trusted LAN).",
		"This app generates zero-knowledge proofs locally. It does not hold wallet keys or earn rewards.",
		"Empty fields mean the value has not been observed yet, not zero.",
	}

	return status{
		App:                "idefy-midnight-proof-server",
		DashboardVersion:   s.cfg.dashVer,
		ProofServerVersion: observedVer,
		Image:              "midnightntwrk/proof-server:" + s.cfg.imageTag,
		ImageDigest:        s.cfg.imageDigest,
		Ledger:             s.cfg.ledger,
		State:              state,
		StateLabel:         label,
		StateDetail:        detail,
		StatusLine:         statusLine,
		Pill:               pill,
		UptimeSeconds:      up,
		DashboardUptimeSec: up,
		GeneratedAt:        time.Now().UTC().Format(time.RFC3339),
		Reachable:          pr.Reachable,
		Busy:               pr.Busy,
		JobQueueFull:       pr.JobQueueFull,
		LatencyMS:          pr.LatencyMS,
		Health:             pr.Health,
		Ready:              pr.Ready,
		ReadyHTTP:          pr.ReadyHTTP,
		HealthHTTP:         pr.HealthHTTP,
		ProofVersions:      versions,
		ZKParams:           disk,
		Endpoints:          s.cfg.endpoints(),
		Samples:            pr.Samples,
		RecentLogLines:     logs,
		Warming:            warming,
		Notes:              notes,
	}
}

func formatDuration(s int64) string {
	if s < 0 {
		s = 0
	}
	d := s / 86400
	h := (s % 86400) / 3600
	m := (s % 3600) / 60
	sec := s % 60
	switch {
	case d > 0:
		return strconv.FormatInt(d, 10) + "d " + strconv.FormatInt(h, 10) + "h"
	case h > 0:
		return strconv.FormatInt(h, 10) + "h " + strconv.FormatInt(m, 10) + "m"
	case m > 0:
		return strconv.FormatInt(m, 10) + "m"
	default:
		return strconv.FormatInt(sec, 10) + "s"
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

func (s *server) routes() http.Handler {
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
			"state":      st.State,
			"reachable":  st.Reachable,
		})
	})
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.buildStatus())
	})
	mux.HandleFunc("/api/logs", s.handleGetLogs)
	mux.HandleFunc("/api/diagnostics", s.handleGetDiagnostics)

	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		log.Fatalf("embed web fs: %v", err)
	}
	fileServer := http.FileServer(http.FS(sub))
	mux.Handle("/", fileServer)
	return withIndexFallback(mux, sub)
}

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

func main() {
	cfg := loadConfig()
	s := &server{
		cfg:  cfg,
		disk: newDiskCache(cfg.zkParamsDir),
		prob: newProber(cfg.serverURL, cfg.httpTimeout),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.prob.loop(ctx)

	srv := &http.Server{
		Addr:              ":" + cfg.port,
		Handler:           s.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("IDEFY Midnight Proof Server dashboard v%s listening on :%s (proof-server=%s)", cfg.dashVer, cfg.port, cfg.serverURL)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("listen: %v", err)
	}
}
