// IDEFY Cardano Data Node (Dolos) status dashboard.
// Zero-dependency Go HTTP server: static status UI, /api/status JSON, /healthz.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed web/*
var webFS embed.FS

var startedAt = time.Now()

type config struct {
	port        string
	minibf      string
	dataDir     string
	budgetGB    float64
	network     string
	syncedLag   time.Duration
	httpTimeout time.Duration
}

func envOr(k, d string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return d
}

func loadConfig() config {
	b, err := strconv.ParseFloat(envOr("DISK_BUDGET_GB", "150"), 64)
	if err != nil || b <= 0 {
		b = 150
	}
	return config{
		port:        envOr("PORT", "8080"),
		minibf:      strings.TrimRight(envOr("DOLOS_MINIBF_URL", "http://dolos:3000"), "/"),
		dataDir:     envOr("DOLOS_DATA_DIR", "/dolos"),
		budgetGB:    b,
		network:     envOr("CARDANO_NETWORK", "Preprod"),
		syncedLag:   10 * time.Minute,
		httpTimeout: 3 * time.Second,
	}
}

// MiniBF /blocks/latest (Blockfrost BlockContent subset).
type minibfBlock struct {
	Time   *int64 `json:"time"`
	Height *int64 `json:"height"`
	Hash   string `json:"hash"`
	Slot   *int64 `json:"slot"`
	Epoch  *int64 `json:"epoch"`
	TxCnt  *int64 `json:"tx_count"`
}

type tipInfo struct {
	Slot       *int64 `json:"slot"`
	Epoch      *int64 `json:"epoch"`
	Height     *int64 `json:"height"`
	Hash       string `json:"hash"`
	Time       *int64 `json:"time_unix"`
	TimeISO    string `json:"time_iso,omitempty"`
	AgeSeconds *int64 `json:"age_seconds"`
	TxCount    *int64 `json:"tx_count"`
}

type diskInfo struct {
	Path        string   `json:"path"`
	Available   bool     `json:"available"`
	UsedBytes   *uint64  `json:"used_bytes"`
	UsedHuman   string   `json:"used_human,omitempty"`
	BudgetBytes uint64   `json:"budget_bytes"`
	BudgetGB    float64  `json:"budget_gb"`
	Percent     *float64 `json:"percent_of_budget"`
	FSFreeBytes *uint64  `json:"filesystem_free_bytes"`
	FSSizeBytes *uint64  `json:"filesystem_size_bytes"`
	Error       string   `json:"error,omitempty"`
}

type endpoint struct {
	Name     string `json:"name"`
	Internal string `json:"internal"`
	Exposure string `json:"exposure"`
}

type status struct {
	App             string     `json:"app"`
	Engine          string     `json:"engine"`
	Network         string     `json:"network"`
	State           string     `json:"state"` // synced | syncing | bootstrapping | unreachable | no_data
	StateDetail     string     `json:"state_detail"`
	MinibfReachable bool       `json:"minibf_reachable"`
	MinibfHealthy   *bool      `json:"minibf_is_healthy"`
	BootstrapMarker bool       `json:"bootstrap_complete_marker"`
	DataPresent     bool       `json:"data_present"`
	Tip             *tipInfo   `json:"tip"`
	Disk            diskInfo   `json:"disk"`
	UptimeSeconds   int64      `json:"dashboard_uptime_seconds"`
	GeneratedAt     string     `json:"generated_at"`
	Endpoints       []endpoint `json:"endpoints"`
	SecurityNotes   []string   `json:"security_notes"`
	UpstreamErrors  []string   `json:"upstream_errors,omitempty"`
}

var endpoints = []endpoint{
	{"MiniBF (Blockfrost-compatible REST)", "http://dolos:3000", "internal umbrel_main_network only"},
	{"MiniKupo (Kupo-compatible)", "http://dolos:1442", "internal umbrel_main_network only"},
	{"UTxO RPC (gRPC / gRPC-Web)", "dolos:50051", "internal umbrel_main_network only"},
	{"Ouroboros node-to-client", "/data/dolos.socket (Unix socket in the Dolos data dir)", "container filesystem only"},
}

var securityNotes = []string{
	"LAN exposure of the Dolos APIs is off by default; no host ports are published in v0.1.",
	"This dashboard is served through the Umbrel app proxy on port 3201 and requires the Umbrel login.",
	"No signing keys live on this node. Dolos only serves chain data and relays submitted transactions.",
	"Dolos is a data node: it trusts its upstream relay and does not independently validate consensus.",
}

type server struct {
	cfg    config
	client *http.Client

	mu       sync.Mutex
	diskAt   time.Time
	diskUsed uint64
}

func (s *server) get(ctx context.Context, path string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.minibf+path, nil)
	if err != nil {
		return 0, nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, body, err
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func nonEmptyDir(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	names, _ := f.Readdirnames(1)
	return len(names) > 0
}

// dirSize walks the data dir; cached for 60 s because the UI polls often.
func (s *server) dirSize() (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.diskAt) < 60*time.Second && !s.diskAt.IsZero() {
		return s.diskUsed, nil
	}
	var total uint64
	err := filepath.WalkDir(s.cfg.dataDir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += uint64(info.Size())
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.diskAt, s.diskUsed = time.Now(), total
	return total, nil
}

func humanBytes(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}

func (s *server) disk() diskInfo {
	budget := uint64(s.cfg.budgetGB * 1e9)
	d := diskInfo{Path: s.cfg.dataDir, BudgetBytes: budget, BudgetGB: s.cfg.budgetGB}
	if !exists(s.cfg.dataDir) {
		d.Error = "data directory not mounted"
		return d
	}
	used, err := s.dirSize()
	if err != nil {
		d.Error = err.Error()
		return d
	}
	d.Available = true
	d.UsedBytes = &used
	d.UsedHuman = humanBytes(used)
	pct := float64(used) / float64(budget) * 100
	d.Percent = &pct
	var st syscall.Statfs_t
	if err := syscall.Statfs(s.cfg.dataDir, &st); err == nil {
		free := st.Bavail * uint64(st.Bsize)
		size := st.Blocks * uint64(st.Bsize)
		d.FSFreeBytes, d.FSSizeBytes = &free, &size
	}
	return d
}

func (s *server) collect(ctx context.Context) status {
	now := time.Now()
	st := status{
		App:           "IDEFY Cardano Data Node (Dolos)",
		Engine:        "TxPipe Dolos v1.6.6",
		Network:       s.cfg.network,
		Disk:          s.disk(),
		UptimeSeconds: int64(now.Sub(startedAt).Seconds()),
		GeneratedAt:   now.UTC().Format(time.RFC3339),
		Endpoints:     endpoints,
		SecurityNotes: securityNotes,
	}
	st.BootstrapMarker = exists(filepath.Join(s.cfg.dataDir, ".idefy-bootstrap-complete"))
	st.DataPresent = nonEmptyDir(filepath.Join(s.cfg.dataDir, "data")) || nonEmptyDir(filepath.Join(s.cfg.dataDir, "snapshot"))

	ctx, cancel := context.WithTimeout(ctx, s.cfg.httpTimeout)
	defer cancel()

	code, body, err := s.get(ctx, "/health")
	if err != nil {
		st.UpstreamErrors = append(st.UpstreamErrors, "GET /health: "+err.Error())
	} else if code == http.StatusOK {
		st.MinibfReachable = true
		var h struct {
			IsHealthy bool `json:"is_healthy"`
		}
		if json.Unmarshal(body, &h) == nil {
			v := h.IsHealthy
			st.MinibfHealthy = &v
		}
	} else {
		st.UpstreamErrors = append(st.UpstreamErrors, fmt.Sprintf("GET /health: HTTP %d", code))
	}

	if st.MinibfReachable {
		code, body, err := s.get(ctx, "/blocks/latest")
		switch {
		case err != nil:
			st.UpstreamErrors = append(st.UpstreamErrors, "GET /blocks/latest: "+err.Error())
		case code == http.StatusOK:
			var b minibfBlock
			if err := json.Unmarshal(body, &b); err != nil {
				st.UpstreamErrors = append(st.UpstreamErrors, "GET /blocks/latest: invalid JSON")
			} else {
				t := &tipInfo{Slot: b.Slot, Epoch: b.Epoch, Height: b.Height, Hash: b.Hash, Time: b.Time, TxCount: b.TxCnt}
				if b.Time != nil {
					t.TimeISO = time.Unix(*b.Time, 0).UTC().Format(time.RFC3339)
					age := now.Unix() - *b.Time
					t.AgeSeconds = &age
				}
				st.Tip = t
			}
		case code == http.StatusServiceUnavailable:
			// Dolos returns 503 from /blocks/latest while it has no tip yet.
			st.UpstreamErrors = append(st.UpstreamErrors, "GET /blocks/latest: HTTP 503 (no chain tip yet)")
		default:
			st.UpstreamErrors = append(st.UpstreamErrors, fmt.Sprintf("GET /blocks/latest: HTTP %d", code))
		}
	}

	switch {
	case st.Tip != nil && st.Tip.AgeSeconds != nil && *st.Tip.AgeSeconds <= int64(s.cfg.syncedLag.Seconds()):
		st.State = "synced"
		st.StateDetail = "Chain tip is recent; Dolos is following the network."
	case st.Tip != nil:
		st.State = "syncing"
		st.StateDetail = "Dolos is serving data but its tip is behind wall-clock time; still catching up."
	case st.MinibfReachable:
		st.State = "syncing"
		st.StateDetail = "Dolos API is up but reports no chain tip yet."
	case !st.BootstrapMarker:
		st.State = "bootstrapping"
		st.StateDetail = "Dolos API is not listening yet and bootstrap has not completed. On a fresh install this is the Mithril snapshot download, verification and ledger rebuild, which can take a long time."
	case st.DataPresent:
		st.State = "unreachable"
		st.StateDetail = "Bootstrap completed earlier, but the Dolos API is not responding (starting, restarting, or stopped)."
	default:
		st.State = "no_data"
		st.StateDetail = "Dolos API is not responding and no chain data was found."
	}
	return st
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		st := s.collect(r.Context())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(st)
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		b, err := fs.ReadFile(sub, "index.html")
		if err != nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(b)
	})
	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func main() {
	cfg := loadConfig()
	s := &server{cfg: cfg, client: &http.Client{Timeout: cfg.httpTimeout}}
	srv := &http.Server{
		Addr:              ":" + cfg.port,
		Handler:           s.routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("idefy dolos dashboard listening on :%s (minibf=%s data=%s)", cfg.port, cfg.minibf, cfg.dataDir)
	log.Fatal(srv.ListenAndServe())
}
