// IDEFY Cardano Relay Node - status dashboard scaffold (v0.1.0).
// Zero-dependency Go HTTP server: Concept 4 skeleton UI, embedded brand assets
// and fonts, /api/health and /api/status built from cardano-node's Prometheus
// endpoint (default http://node:12798/metrics). EKG (node:12788) is probed only
// for reachability; see README for why Prometheus is the primary source.
package main

import (
	"bufio"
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
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed all:web
var webFS embed.FS

const dashboardVersion = "0.1.0"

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
	metricsURL  string
	ekgAddr     string
	network     string
	inbound     bool
	ledgerDB    string
	nodeVersion string
	timeout     time.Duration
}

func loadConfig() config {
	return config{
		port:        envOr("PORT", "3202"),
		metricsURL:  envOr("NODE_METRICS_URL", "http://node:12798/metrics"),
		ekgAddr:     envOr("NODE_EKG_ADDR", "node:12788"),
		network:     envOr("CARDANO_NETWORK", "Preprod"),
		inbound:     strings.EqualFold(envOr("INBOUND_P2P", "disabled"), "enabled"),
		ledgerDB:    envOr("LEDGER_DB_BACKEND", "UTxO-HD LSM"),
		nodeVersion: envOr("CARDANO_NODE_VERSION", "11.2.4"),
		timeout:     3 * time.Second,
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
			k := strings.IndexAny(line, " \t")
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

// metric looks up a metric by its suffix after the metrics prefix, e.g.
// "blockNum_int" matches "cardano_node_metrics_blockNum_int". Suffix matching
// keeps the dashboard working if the configured prefix differs.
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

// ---------- status model ----------

type peers struct {
	Hot      *int64 `json:"hot"`
	Warm     *int64 `json:"warm"`
	Cold     *int64 `json:"cold"`
	Inbound  *int64 `json:"inbound"`
	Outbound *int64 `json:"outbound"`
}

type chain struct {
	Block       *int64   `json:"block"`
	Slot        *int64   `json:"slot"`
	Epoch       *int64   `json:"epoch"`
	SlotInEpoch *int64   `json:"slotInEpoch"`
	Density     *float64 `json:"density"`
	TxsMempool  *int64   `json:"txsInMempool"`
}

type status struct {
	DashboardVersion string   `json:"dashboardVersion"`
	App              string   `json:"app"`
	NodeVersion      string   `json:"nodeVersion"`
	LedgerBackend    string   `json:"ledgerBackend"`
	Network          string   `json:"network"`
	State            string   `json:"state"` // offline | bootstrapping | syncing | synced
	MetricsReachable bool     `json:"metricsReachable"`
	EKGReachable     bool     `json:"ekgReachable"`
	InboundP2P       string   `json:"inboundP2P"` // disabled | enabled
	P2PMode          string   `json:"p2pMode"`
	Chain            chain    `json:"chain"`
	Peers            peers    `json:"peers"`
	MemoryBytes      *int64   `json:"memoryBytes"`
	NodeUptimeSec    *int64   `json:"nodeUptimeSeconds"`
	Notes            []string `json:"notes"`
	UpdatedAt        string   `json:"updatedAt"`
}

type server struct {
	cfg    config
	client *http.Client

	mu       sync.Mutex
	cached   *status
	cachedAt time.Time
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

func (s *server) status(ctx context.Context) status {
	s.mu.Lock()
	if s.cached != nil && time.Since(s.cachedAt) < 2*time.Second {
		st := *s.cached
		s.mu.Unlock()
		return st
	}
	s.mu.Unlock()

	st := status{
		DashboardVersion: dashboardVersion,
		App:              "Cardano Relay Node",
		NodeVersion:      s.cfg.nodeVersion,
		LedgerBackend:    s.cfg.ledgerDB,
		Network:          s.cfg.network,
		State:            "offline",
		InboundP2P:       "disabled",
		P2PMode:          "Outbound-only P2P",
		Notes:            []string{},
		UpdatedAt:        time.Now().UTC().Format(time.RFC3339),
	}
	if s.cfg.inbound {
		st.InboundP2P = "enabled"
		st.P2PMode = "Inbound TCP 3001 enabled (opt-in)"
	}

	samples, err := s.scrape(ctx)
	if err != nil {
		st.Notes = append(st.Notes, "cardano-node metrics unavailable: "+err.Error())
	} else {
		st.MetricsReachable = true
		st.Chain = chain{
			Block:       asInt(metric(samples, "blockNum_int")),
			Slot:        asInt(metric(samples, "slotNum_int")),
			Epoch:       asInt(metric(samples, "epoch_int")),
			SlotInEpoch: asInt(metric(samples, "slotInEpoch_int")),
			Density:     metric(samples, "density_real"),
			TxsMempool:  asInt(metric(samples, "txsInMempool_int")),
		}
		st.Peers = peers{
			Hot:      asInt(metric(samples, "peerSelection_Hot")),
			Warm:     asInt(metric(samples, "peerSelection_Warm")),
			Cold:     asInt(metric(samples, "peerSelection_Cold")),
			Inbound:  asInt(metricAny(samples, "connectionManager_inboundConns", "connectionManager_incomingConns")),
			Outbound: asInt(metricAny(samples, "connectionManager_outboundConns", "connectionManager_outgoingConns")),
		}
		st.MemoryBytes = asInt(metricAny(samples, "mem_resident_int", "rts_gc_current_bytes_used", "rts_gc_max_bytes_used"))
		st.NodeUptimeSec = asInt(metric(samples, "nodeStartTime_int"))

		switch {
		case st.Chain.Slot == nil && st.Chain.Block == nil:
			st.State = "bootstrapping"
			st.Notes = append(st.Notes, "metrics endpoint is up but chain metrics are not reported yet")
		case st.Chain.Slot != nil && *st.Chain.Slot == 0 && (st.Chain.Block == nil || *st.Chain.Block == 0):
			st.State = "bootstrapping"
		default:
			// Scaffold heuristic: treat the node as synced when it reports peers in
			// the hot set and a non-zero tip. A wallclock-based tip check is a
			// follow-up once real node output has been captured.
			if st.Peers.Hot != nil && *st.Peers.Hot > 0 {
				st.State = "synced"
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
	mux.HandleFunc("GET /{$}", serveFile("index.html", "no-store"))
	mux.HandleFunc("GET /favicon.svg", serveFile("brand/idefy-favicon.svg", "public, max-age=86400"))
	mux.HandleFunc("GET /favicon.ico", serveFile("brand/idefy-favicon.svg", "public, max-age=86400"))
	mux.HandleFunc("GET /assets/", func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(r.URL.Path, "/assets/")
		if rel == "" || strings.Contains(rel, "..") || !(strings.HasPrefix(rel, "fonts/") || strings.HasPrefix(rel, "brand/")) {
			http.NotFound(w, r)
			return
		}
		serveFile(rel, "public, max-age=86400")(w, r)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'")
		mux.ServeHTTP(w, r)
	})
}

func main() {
	cfg := loadConfig()
	s := &server{cfg: cfg, client: &http.Client{Timeout: cfg.timeout}}
	srv := &http.Server{
		Addr:              ":" + cfg.port,
		Handler:           s.routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("idefy cardano relay dashboard %s listening on :%s (metrics=%s ekg=%s network=%s)", dashboardVersion, cfg.port, cfg.metricsURL, cfg.ekgAddr, cfg.network)
	log.Fatal(srv.ListenAndServe())
}
