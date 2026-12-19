// IDEFY Cardano Data Node (Dolos) status dashboard + multi-relay failover proxy v0.3.2.
// Zero-dependency Go HTTP server: static status UI, embedded brand assets and
// fonts, /api/status JSON, /healthz.
package main

import (
	"bufio"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed all:web
var webFS embed.FS

const (
	dashboardVersion = "0.3.2"
	historyCapacity  = 60
	historyInterval  = 10 * time.Second
	bootstrapMarker  = ".idefy-bootstrap-complete"
)

var startedAt = time.Now()

func init() {
	_ = mime.AddExtensionType(".woff2", "font/woff2")
	_ = mime.AddExtensionType(".svg", "image/svg+xml")
}

type config struct {
	port        string
	minibf      string
	dataDir     string
	budgetGB    float64
	network     string
	syncedLag   time.Duration
	httpTimeout time.Duration
	proxy       proxyConfig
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
	probeSec, err := strconv.Atoi(envOr("RELAY_PROBE_INTERVAL_SECONDS", "30"))
	if err != nil || probeSec < 1 {
		probeSec = 30
	}
	stallSec, err := strconv.ParseInt(envOr("STALL_THRESHOLD_SECONDS", "180"), 10, 64)
	if err != nil || stallSec < 5 {
		stallSec = 180
	}
	cooldownSec, err := strconv.Atoi(envOr("FAILOVER_COOLDOWN_SECONDS", "60"))
	if err != nil || cooldownSec < 1 {
		cooldownSec = 60
	}
	allowLoop := envOr("ALLOW_LOOPBACK_RELAYS", "0") == "1" || strings.EqualFold(envOr("ALLOW_LOOPBACK_RELAYS", "0"), "true")
	netName := envOr("CARDANO_NETWORK", "Preprod")
	return config{
		port:        envOr("PORT", "8080"),
		minibf:      strings.TrimRight(envOr("DOLOS_MINIBF_URL", "http://dolos:3000"), "/"),
		dataDir:     envOr("DOLOS_DATA_DIR", "/dolos"),
		budgetGB:    b,
		network:     netName,
		syncedLag:   10 * time.Minute,
		httpTimeout: 3 * time.Second,
		proxy: proxyConfig{
			listenAddr:     envOr("RELAY_PROXY_LISTEN", ":30010"),
			configPath:     envOr("RELAYS_CONFIG_PATH", "/dashboard-data/relays.json"),
			probeInterval:  time.Duration(probeSec) * time.Second,
			stallThreshold: stallSec,
			cooldown:       time.Duration(cooldownSec) * time.Second,
			allowLoopback:  allowLoop,
			network:        netName,
		},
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
	Size   *int64 `json:"size"`
}

type recentBlock struct {
	Height     *int64 `json:"height"`
	Slot       *int64 `json:"slot"`
	Epoch      *int64 `json:"epoch"`
	Hash       string `json:"hash"`
	Time       *int64 `json:"time_unix"`
	AgeSeconds *int64 `json:"age_seconds"`
	TxCount    *int64 `json:"tx_count"`
	Size       *int64 `json:"size,omitempty"`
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

// configured is read from the read-only dolos.toml in the data dir.
type configured struct {
	Available         bool   `json:"available"`
	Source            string `json:"source"`
	File              string `json:"file"`
	UpstreamPeer      string `json:"upstream_peer_address,omitempty"`
	MithrilAggregator string `json:"mithril_aggregator,omitempty"`
	MiniBFListen      string `json:"minibf_listen_address,omitempty"`
	MiniKupoListen    string `json:"minikupo_listen_address,omitempty"`
	GRPCListen        string `json:"grpc_listen_address,omitempty"`
	OuroborosListen   string `json:"ouroboros_listen_path,omitempty"`
	MaxHistorySeconds *int64 `json:"max_history_seconds,omitempty"`
	Error             string `json:"error,omitempty"`
}

type bootstrapInfo struct {
	Complete        bool     `json:"complete"`
	InProgress      bool     `json:"in_progress"`
	SnapshotPresent bool     `json:"snapshot_present"`
	SnapshotBytes   *uint64  `json:"snapshot_bytes,omitempty"`
	SnapshotHuman   string   `json:"snapshot_human,omitempty"`
	SnapshotFiles   *int     `json:"snapshot_files,omitempty"`
	ElapsedSeconds  *int64   `json:"elapsed_seconds,omitempty"`
	Stage           string   `json:"stage"`
	StageDetail     string   `json:"stage_detail"`
	PercentComplete *float64 `json:"percent_complete"` // v0.3.1: parsed Mithril progress when available, else null
	MeasurementNote string   `json:"measurement_note"`

	// v0.3.1 structured bootstrap progress (parsed from the Mithril log captured
	// by the entrypoint, falling back to the snapshot/ directory size).
	Percent         *float64 `json:"percent"`
	DownloadedBytes *uint64  `json:"downloaded_bytes,omitempty"`
	DownloadedHuman string   `json:"downloaded_human,omitempty"`
	TotalBytes      *uint64  `json:"total_bytes,omitempty"`
	TotalHuman      string   `json:"total_human,omitempty"`
	FilesDone       *int64   `json:"files_done,omitempty"`
	FilesTotal      *int64   `json:"files_total,omitempty"`
	Phase           string   `json:"phase,omitempty"`
	PhaseKey        string   `json:"phase_key,omitempty"`
	ElapsedHuman    string   `json:"elapsed_human,omitempty"`
	RateHuman       string   `json:"rate_human,omitempty"`
	ETAHuman        string   `json:"eta_human,omitempty"`
	ETASeconds      *int64   `json:"eta_seconds,omitempty"`
	ProgressSource  string   `json:"progress_source,omitempty"`
	LogAvailable    bool     `json:"log_available"`
	Indeterminate   bool     `json:"indeterminate"`
	RawLogs         []string `json:"raw_logs"`
}

type connection struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"` // upstream | bootstrap | local_api
	Target string `json:"target"`
	Status string `json:"status"` // reachable | not_reachable | configured | present | not_observed | not_configured | unknown
	Source string `json:"source"` // probed | configured | inferred from tip age | observed on disk
	Detail string `json:"detail,omitempty"`
}

type connectionsInfo struct {
	ConfigFile string       `json:"config_file"`
	ConfigRead bool         `json:"config_read"`
	Items      []connection `json:"items"`
	Note       string       `json:"note"`
}

type historySample struct {
	T          int64  `json:"t"`
	State      string `json:"state"`
	Slot       *int64 `json:"slot"`
	Height     *int64 `json:"height"`
	AgeSeconds *int64 `json:"age_seconds"`
}

type historyInfo struct {
	IntervalSeconds int             `json:"interval_seconds"`
	Capacity        int             `json:"capacity"`
	Samples         []historySample `json:"samples"`
}

type status struct {
	App             string          `json:"app"`
	DashboardVer    string          `json:"dashboard_version"`
	Engine          string          `json:"engine"`
	Network         string          `json:"network"`
	State           string          `json:"state"` // synced | syncing | bootstrapping | unreachable | no_data
	StateDetail     string          `json:"state_detail"`
	MinibfReachable bool            `json:"minibf_reachable"`
	MinibfHealthy   *bool           `json:"minibf_is_healthy"`
	BootstrapMarker bool            `json:"bootstrap_complete_marker"`
	DataPresent     bool            `json:"data_present"`
	Tip             *tipInfo        `json:"tip"`
	Disk            diskInfo        `json:"disk"`
	UptimeSeconds   int64           `json:"dashboard_uptime_seconds"`
	GeneratedAt     string          `json:"generated_at"`
	Endpoints       []endpoint      `json:"endpoints"`
	SecurityNotes   []string        `json:"security_notes"`
	UpstreamErrors  []string        `json:"upstream_errors,omitempty"`
	Configured      configured      `json:"configured"`
	Bootstrap       bootstrapInfo   `json:"bootstrap"`
	Connections     connectionsInfo `json:"connections"`
	TipHistory      historyInfo     `json:"tip_history"`
	RelayPool       RelayPoolStatus `json:"relay_pool"`
	RecentBlocks    []recentBlock   `json:"recent_blocks"`
}

var endpoints = []endpoint{
	{"MiniBF (Blockfrost-compatible REST)", "http://dolos:3000", "internal umbrel_main_network only"},
	{"MiniKupo (Kupo-compatible)", "http://dolos:1442", "internal umbrel_main_network only"},
	{"UTxO RPC (gRPC / gRPC-Web)", "dolos:50051", "internal umbrel_main_network only"},
	{"Ouroboros node-to-client", "/data/dolos.socket (Unix socket in the Dolos data dir)", "container filesystem only"},
}

var securityNotes = []string{
	"LAN exposure of the Dolos APIs is off by default; no host ports are published.",
	"This dashboard is served through the Umbrel app proxy on port 3201 and requires the Umbrel login.",
	"No signing keys live on this node. Dolos only serves chain data and relays submitted transactions.",
	"Dolos is a data node: it trusts its upstream relay and does not independently validate consensus.",
}

type server struct {
	cfg    config
	client *http.Client
	proxy  *relayProxy

	blocksMu      sync.Mutex
	blocksTipHash string
	blocksCached  []minibfBlock

	mu       sync.Mutex
	diskAt   time.Time
	diskUsed uint64

	histMu  sync.Mutex
	history []historySample

	bootMu    sync.Mutex
	bootSince time.Time // first time this dashboard process observed an unfinished bootstrap
	bootTrack bootstrapTracker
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

// ---- dolos.toml (minimal, read-only reader for the few keys the UI shows) ----

func unquoteToml(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		inner := v[1 : len(v)-1]
		if v[0] == '"' {
			if u, err := strconv.Unquote(v); err == nil {
				return u
			}
		}
		return inner
	}
	// strip trailing comment on bare values
	if i := strings.Index(v, " #"); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	return v
}

// stripComment removes a # comment that is outside quotes.
func stripComment(line string) string {
	inS, inD := false, false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '\'' && !inD:
			inS = !inS
		case c == '"' && !inS:
			inD = !inD
		case c == '#' && !inS && !inD:
			return line[:i]
		}
	}
	return line
}

func (s *server) readDolosConfig() configured {
	p := filepath.Join(s.cfg.dataDir, "dolos.toml")
	c := configured{Source: "configured", File: "dolos.toml"}
	f, err := os.Open(p)
	if err != nil {
		c.Error = "dolos.toml not found in the data dir (seeded on first start)"
		return c
	}
	defer f.Close()
	c.Available = true
	section := ""
	sc := bufio.NewScanner(io.LimitReader(f, 1<<20))
	for sc.Scan() {
		line := strings.TrimSpace(stripComment(sc.Text()))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(strings.Trim(line, "[]"))
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key, val := strings.TrimSpace(k), unquoteToml(v)
		switch section + "." + key {
		case "upstream.peer_address":
			c.UpstreamPeer = val
		case "mithril.aggregator":
			c.MithrilAggregator = val
		case "serve.minibf.listen_address":
			c.MiniBFListen = val
		case "serve.minikupo.listen_address":
			c.MiniKupoListen = val
		case "serve.grpc.listen_address":
			c.GRPCListen = val
		case "serve.ouroboros.listen_path":
			c.OuroborosListen = val
		case "sync.max_history":
			if n, err := strconv.ParseInt(val, 10, 64); err == nil {
				c.MaxHistorySeconds = &n
			}
		}
	}
	return c
}

// ---- Mithril bootstrap progress from the snapshot/ directory ----

func (s *server) bootstrap(now time.Time, marker, minibfReachable bool, hasTip bool) bootstrapInfo {
	b := bootstrapInfo{
		Complete:        marker,
		PercentComplete: nil,
		MeasurementNote: "Bytes are the size of the Mithril download directory (snapshot/). Dolos does not report the snapshot's total size, so no percentage is shown.",
	}
	snap := filepath.Join(s.cfg.dataDir, "snapshot")
	var bytes uint64
	files := 0
	var oldest time.Time
	present := false
	if fi, err := os.Stat(snap); err == nil && fi.IsDir() {
		present = true
		oldest = fi.ModTime()
		_ = filepath.WalkDir(snap, func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if info, err := d.Info(); err == nil && info.ModTime().Before(oldest) {
				oldest = info.ModTime()
			}
			if d.Type().IsRegular() {
				if info, err := d.Info(); err == nil {
					bytes += uint64(info.Size())
					files++
				}
			}
			return nil
		})
	}
	b.SnapshotPresent = present

	s.bootMu.Lock()
	if marker {
		s.bootSince = time.Time{}
		s.bootTrack.Reset()
	} else if s.bootSince.IsZero() {
		s.bootSince = now
	}
	since := s.bootSince
	s.bootMu.Unlock()

	if marker {
		b.Stage = "complete"
		b.StageDetail = "Bootstrap completion marker present."
		b.RawLogs = []string{}
		return b // bytes/elapsed omitted (0) once complete
	}
	b.InProgress = true
	b.SnapshotBytes = &bytes
	b.SnapshotHuman = humanBytes(bytes)
	b.SnapshotFiles = &files

	start := since
	if present && !oldest.IsZero() && oldest.Before(start) {
		start = oldest
	}
	el := int64(now.Sub(start).Seconds())
	if el < 0 {
		el = 0
	}
	b.ElapsedSeconds = &el

	switch {
	case minibfReachable || hasTip:
		b.Stage = "finishing"
		b.StageDetail = "Dolos API is up; waiting for the bootstrap completion marker."
	case present && files > 0:
		b.Stage = "snapshot"
		b.StageDetail = "Mithril snapshot download / verification / ledger rebuild in progress."
	default:
		b.Stage = "starting"
		b.StageDetail = "Bootstrap not finished; no snapshot files observed yet."
	}
	s.attachBootstrapProgress(&b, bytes, el)
	return b
}

// attachBootstrapProgress fills the v0.3.1 structured progress fields.
func (s *server) attachBootstrapProgress(b *bootstrapInfo, snapBytes uint64, elapsed int64) {
	b.RawLogs = []string{}
	var p bootstrapProgress
	logPath := filepath.Join(s.cfg.dataDir, bootstrapLogName)
	if raw, ok := readTail(logPath, bootstrapTailMax); ok && len(raw) > 0 {
		p = parseBootstrapLog(raw)
	} else {
		p = bootstrapProgress{Source: "snapshot_dir", RawLogs: []string{}}
	}
	p = s.bootTrack.Apply(logPath, p)

	// Phase: prefer the log; otherwise infer from disk/API state.
	if p.PhaseKey == "" || p.PhaseKey == "starting" {
		switch b.Stage {
		case "finishing":
			p.PhaseKey, p.Phase = "starting_node", "Starting node"
		case "snapshot":
			if p.PhaseKey == "" || !p.LogAvailable {
				p.PhaseKey, p.Phase = "downloading", "Downloading snapshot"
			}
		default:
			if p.Phase == "" {
				p.PhaseKey, p.Phase = "starting", "Preparing bootstrap"
			}
		}
	}
	if b.Stage == "finishing" && p.PhaseKey != "starting_node" {
		p.PhaseKey, p.Phase = "starting_node", "Starting node"
	}

	// Downloaded bytes: prefer byte stats from the log; otherwise snapshot dir size.
	if p.DownloadedBytes == nil && snapBytes > 0 {
		v := snapBytes
		p.DownloadedBytes = &v
		p.DownloadedHuman = humanBytes(v)
		if p.Source != "mithril_log" {
			p.Source = "snapshot_dir"
		}
	}

	// Elapsed: prefer the indicatif elapsed clock from the log (survives dashboard restarts).
	el := elapsed
	if p.ElapsedSeconds != nil && *p.ElapsedSeconds > 0 {
		el = *p.ElapsedSeconds
	}
	b.ElapsedSeconds = &el

	// Rate + ETA derived from progress over elapsed time.
	if el > 5 {
		if p.DownloadedBytes != nil && *p.DownloadedBytes > 0 && p.PhaseKey == "downloading" {
			rate := float64(*p.DownloadedBytes) / float64(el)
			if rate > 0 {
				p.RateHuman = humanBytes(uint64(rate)) + "/s"
				if p.TotalBytes != nil && *p.TotalBytes > *p.DownloadedBytes {
					eta := int64(float64(*p.TotalBytes-*p.DownloadedBytes) / rate)
					p.ETASeconds = &eta
					p.ETAHuman = fmtDurationHuman(eta)
				}
			}
		}
		if p.Percent != nil && *p.Percent > 0.5 && *p.Percent < 100 && p.ETAHuman == "" {
			eta := int64(float64(el) * (100 - *p.Percent) / *p.Percent)
			p.ETASeconds = &eta
			p.ETAHuman = fmtDurationHuman(eta)
		}
	}

	b.Percent = p.Percent
	b.PercentComplete = p.Percent
	b.DownloadedBytes = p.DownloadedBytes
	b.DownloadedHuman = p.DownloadedHuman
	b.TotalBytes = p.TotalBytes
	b.TotalHuman = p.TotalHuman
	b.FilesDone = p.FilesDone
	b.FilesTotal = p.FilesTotal
	b.Phase = p.Phase
	b.PhaseKey = p.PhaseKey
	b.ElapsedHuman = fmtDurationHuman(el)
	b.RateHuman = p.RateHuman
	b.ETAHuman = p.ETAHuman
	b.ETASeconds = p.ETASeconds
	b.ProgressSource = p.Source
	b.LogAvailable = p.LogAvailable
	b.Indeterminate = p.Percent == nil
	b.RawLogs = p.RawLogs
	if p.LogAvailable {
		b.MeasurementNote = "Progress parsed from the Mithril bootstrap log captured by the entrypoint; raw lines are kept only for the collapsed log drawer."
	} else {
		b.MeasurementNote = "No Mithril bootstrap log captured yet; bytes are the size of the snapshot/ directory and no percentage is shown."
	}
}

// ---- connections (truthful: each item says where its status comes from) ----

func portOf(listen string) string {
	if i := strings.LastIndex(listen, ":"); i >= 0 && i < len(listen)-1 {
		return listen[i+1:]
	}
	return ""
}

func (s *server) connections(st *status, c configured) connectionsInfo {
	out := connectionsInfo{
		ConfigFile: "dolos.toml (read-only, in the Dolos data dir)",
		ConfigRead: c.Available,
		Note:       "Dolos v1.6.6 exposes no peer list or connection count to this dashboard. The upstream relay and Mithril aggregator are the configured values; only the MiniBF API and the node-to-client socket are probed.",
	}
	up := connection{ID: "upstream", Name: "Upstream relay", Kind: "upstream", Target: c.UpstreamPeer, Source: "configured"}
	switch {
	case c.UpstreamPeer == "":
		up.Status, up.Target = "not_configured", "not found in dolos.toml"
	case st.State == "synced":
		up.Status, up.Source = "configured", "configured · tip current (inferred from tip age)"
	case st.State == "syncing":
		up.Status, up.Source = "configured", "configured · catching up (inferred from tip age)"
	default:
		up.Status = "configured"
	}
	up.Detail = "Relay Dolos syncs blocks from. Connection liveness is not reported by Dolos."
	out.Items = append(out.Items, up)

	mi := connection{ID: "mithril", Name: "Mithril aggregator", Kind: "bootstrap", Target: c.MithrilAggregator, Source: "configured"}
	if c.MithrilAggregator == "" {
		mi.Status, mi.Target = "not_configured", "not found in dolos.toml"
	} else if st.BootstrapMarker {
		mi.Status = "configured"
		mi.Detail = "Used only during bootstrap; bootstrap is complete."
	} else {
		mi.Status = "configured"
		mi.Detail = "Snapshot source while bootstrapping."
	}
	out.Items = append(out.Items, mi)

	mb := connection{ID: "minibf", Name: "MiniBF", Kind: "local_api", Target: "http://dolos:3000", Source: "probed"}
	if st.MinibfReachable {
		mb.Status = "reachable"
	} else {
		mb.Status = "not_reachable"
	}
	if p := portOf(c.MiniBFListen); p != "" {
		mb.Target = "http://dolos:" + p
	}
	out.Items = append(out.Items, mb)

	mk := connection{ID: "minikupo", Name: "MiniKupo", Kind: "local_api", Target: "http://dolos:1442", Source: "configured", Status: "configured"}
	if p := portOf(c.MiniKupoListen); p != "" {
		mk.Target = "http://dolos:" + p
	} else if c.Available {
		mk.Status = "not_configured"
	}
	mk.Detail = "Not probed by the dashboard."
	out.Items = append(out.Items, mk)

	gr := connection{ID: "utxorpc", Name: "UTxO RPC", Kind: "local_api", Target: "dolos:50051", Source: "configured", Status: "configured"}
	if p := portOf(c.GRPCListen); p != "" {
		gr.Target = "dolos:" + p
	} else if c.Available {
		gr.Status = "not_configured"
	}
	gr.Detail = "gRPC / gRPC-Web. Not probed by the dashboard."
	out.Items = append(out.Items, gr)

	sockName := "dolos.socket"
	if c.OuroborosListen != "" {
		sockName = filepath.Base(c.OuroborosListen)
	}
	so := connection{ID: "n2c", Name: "Ouroboros node-to-client", Kind: "local_api", Target: "/data/" + sockName, Source: "observed on disk"}
	if fi, err := os.Stat(filepath.Join(s.cfg.dataDir, sockName)); err == nil && fi.Mode()&os.ModeSocket != 0 {
		so.Status = "present"
	} else {
		so.Status = "not_observed"
	}
	so.Detail = "Unix socket inside the Dolos container; checked for existence only."
	out.Items = append(out.Items, so)
	return out
}

// ---- tip history ring buffer ----

func (s *server) record(st status, now time.Time) {
	h := historySample{T: now.Unix(), State: st.State}
	if st.Tip != nil {
		h.Slot, h.Height, h.AgeSeconds = st.Tip.Slot, st.Tip.Height, st.Tip.AgeSeconds
	}
	s.histMu.Lock()
	defer s.histMu.Unlock()
	if n := len(s.history); n > 0 && now.Unix()-s.history[n-1].T < 2 {
		s.history[n-1] = h // collapse near-simultaneous samples
		return
	}
	s.history = append(s.history, h)
	if len(s.history) > historyCapacity {
		s.history = append([]historySample(nil), s.history[len(s.history)-historyCapacity:]...)
	}
}

func (s *server) historySnapshot() historyInfo {
	s.histMu.Lock()
	defer s.histMu.Unlock()
	out := historyInfo{IntervalSeconds: int(historyInterval.Seconds()), Capacity: historyCapacity, Samples: make([]historySample, len(s.history))}
	copy(out.Samples, s.history)
	return out
}

func (s *server) sampleLoop() {
	t := time.NewTicker(historyInterval)
	defer t.Stop()
	for range t.C {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		st := s.collect(ctx)
		cancel()
		s.record(st, time.Now())
	}
}

func (s *server) collect(ctx context.Context) status {
	now := time.Now()
	st := status{
		App:           "IDEFY Cardano Data Node (Dolos)",
		DashboardVer:  dashboardVersion,
		Engine:        "TxPipe Dolos v1.6.6",
		Network:       s.cfg.network,
		Disk:          s.disk(),
		UptimeSeconds: int64(now.Sub(startedAt).Seconds()),
		GeneratedAt:   now.UTC().Format(time.RFC3339),
		Endpoints:     endpoints,
		SecurityNotes: securityNotes,
	}
	st.BootstrapMarker = exists(filepath.Join(s.cfg.dataDir, bootstrapMarker))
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

	var latestBlock *minibfBlock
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
				latestBlock = &b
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
	case !st.BootstrapMarker:
		// MiniBF may flap up (health 200, no tip) while Mithril is still
		// running. Keep state=bootstrapping so the UI never unmounts the
		// bootstrap card between 2s polls.
		st.State = "bootstrapping"
		if st.MinibfReachable {
			st.StateDetail = "Dolos API is up but bootstrap has not completed (Mithril snapshot download, verification and ledger rebuild)."
		} else {
			st.StateDetail = "Dolos API is not listening yet and bootstrap has not completed. On a fresh install this is the Mithril snapshot download, verification and ledger rebuild, which can take a long time."
		}
	case st.MinibfReachable:
		st.State = "syncing"
		st.StateDetail = "Dolos API is up but reports no chain tip yet."
	case st.DataPresent:
		st.State = "unreachable"
		st.StateDetail = "Bootstrap completed earlier, but the Dolos API is not responding (starting, restarting, or stopped)."
	default:
		st.State = "no_data"
		st.StateDetail = "Dolos API is not responding and no chain data was found."
	}

	if latestBlock != nil {
		st.RecentBlocks = s.recentBlocks(ctx, *latestBlock, now)
	}
	if s.proxy != nil {
		var tipAge *int64
		if st.Tip != nil {
			tipAge = st.Tip.AgeSeconds
		}
		s.proxy.CheckTipStall(st.MinibfReachable, tipAge)
		st.RelayPool = s.proxy.Status()
	}
	st.Configured = s.readDolosConfig()
	st.Bootstrap = s.bootstrap(now, st.BootstrapMarker, st.MinibfReachable, st.Tip != nil)
	st.Connections = s.connections(&st, st.Configured)
	return st
}

// recentBlocks returns up to 5 latest blocks (latest + 4 previous) from MiniBF,
// cached by tip hash so we never hammer MiniBF between blocks.
func (s *server) recentBlocks(ctx context.Context, latest minibfBlock, now time.Time) []recentBlock {
	var raw []minibfBlock
	s.blocksMu.Lock()
	if latest.Hash != "" && latest.Hash == s.blocksTipHash && len(s.blocksCached) > 0 {
		raw = append([]minibfBlock(nil), s.blocksCached...)
	}
	s.blocksMu.Unlock()

	if len(raw) == 0 {
		raw = []minibfBlock{latest}
		if latest.Hash != "" {
			code, body, err := s.get(ctx, "/blocks/"+latest.Hash+"/previous?count=4&order=desc")
			if err == nil && code == http.StatusOK {
				var prev []minibfBlock
				if json.Unmarshal(body, &prev) == nil {
					for _, pb := range prev {
						if len(raw) >= 5 {
							break
						}
						raw = append(raw, pb)
					}
				}
			}
		}
		s.blocksMu.Lock()
		s.blocksTipHash = latest.Hash
		s.blocksCached = append([]minibfBlock(nil), raw...)
		s.blocksMu.Unlock()
	}

	out := make([]recentBlock, 0, len(raw))
	for _, b := range raw {
		rb := recentBlock{
			Height:  b.Height,
			Slot:    b.Slot,
			Epoch:   b.Epoch,
			Hash:    b.Hash,
			Time:    b.Time,
			TxCount: b.TxCnt,
			Size:    b.Size,
		}
		if b.Time != nil {
			age := now.Unix() - *b.Time
			if age < 0 {
				age = 0
			}
			rb.AgeSeconds = &age
		}
		out = append(out, rb)
	}
	return out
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
		s.record(st, time.Now())
		st.TipHistory = s.historySnapshot()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(st)
	})
	serveFile := func(name, cache string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			b, err := fs.ReadFile(sub, name)
			if err != nil {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
				w.Header().Set("Content-Type", ct)
			}
			w.Header().Set("Cache-Control", cache)
			_, _ = w.Write(b)
		}
	}
	writeJSON := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(v)
	}
	writeErr := func(w http.ResponseWriter, code int, msg string) {
		writeJSON(w, code, map[string]string{"error": msg})
	}
	mux.HandleFunc("GET /api/relays", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, s.proxy.Status())
	})
	mux.HandleFunc("POST /api/relays", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		var req struct {
			Name    string `json:"name"`
			Address string `json:"address"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		st, err := s.proxy.AddRelay(req.Name, req.Address)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, st)
	})
	mux.HandleFunc("PUT /api/relays", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		var req struct {
			Order []string `json:"order"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		st, err := s.proxy.ReorderRelays(req.Order)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("DELETE /api/relays/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		st, err := s.proxy.DeleteRelay(id)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("POST /api/relays/failover", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		var req struct {
			TargetID string `json:"target_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		st, err := s.proxy.ManualFailover(strings.TrimSpace(req.TargetID))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, st)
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
	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'")
		next.ServeHTTP(w, r)
	})
}

func main() {
	cfg := loadConfig()
	proxy := newRelayProxy(cfg.proxy)
	if err := proxy.Start(); err != nil {
		log.Fatalf("relay-proxy failed to start: %v", err)
	}
	s := &server{cfg: cfg, client: &http.Client{Timeout: cfg.httpTimeout}, proxy: proxy}
	go s.sampleLoop()
	srv := &http.Server{
		Addr:              ":" + cfg.port,
		Handler:           s.routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("idefy dolos dashboard %s listening on :%s (minibf=%s data=%s)", dashboardVersion, cfg.port, cfg.minibf, cfg.dataDir)
	log.Fatal(srv.ListenAndServe())
}
