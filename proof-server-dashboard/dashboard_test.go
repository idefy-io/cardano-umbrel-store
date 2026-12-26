package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type mockOpts struct {
	readyStatus    int
	readyBody      readyPayload
	healthBody     healthPayload
	version        string
	proofVersions  []string
	versionStatus  int
	proofVerStatus int
}

func startMockProofServer(t *testing.T, opt mockOpts) *httptest.Server {
	t.Helper()
	if opt.readyStatus == 0 {
		opt.readyStatus = http.StatusOK
	}
	if opt.versionStatus == 0 {
		opt.versionStatus = http.StatusOK
	}
	if opt.proofVerStatus == 0 {
		opt.proofVerStatus = http.StatusOK
	}
	if opt.version == "" {
		opt.version = "9.0.2"
	}
	if opt.proofVersions == nil {
		opt.proofVersions = []string{"V2", "V3"}
	}
	if opt.healthBody.Status == "" {
		opt.healthBody.Status = "ok"
		opt.healthBody.Timestamp = "2026-12-26T14:00:00Z"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/version", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(opt.versionStatus)
		_, _ = w.Write([]byte(opt.version))
	})
	mux.HandleFunc("/proof-versions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(opt.proofVerStatus)
		_ = json.NewEncoder(w).Encode(opt.proofVersions)
	})
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(opt.healthBody)
	})
	mux.HandleFunc("/ready", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(opt.readyStatus)
		_ = json.NewEncoder(w).Encode(opt.readyBody)
	})
	return httptest.NewServer(mux)
}

func newTestServer(t *testing.T, proofURL, zkDir string) *server {
	t.Helper()
	if zkDir == "" {
		zkDir = t.TempDir()
	}
	return &server{
		cfg: config{
			port:        "0",
			dashVer:     "0.1.2",
			serverURL:   proofURL,
			imageTag:    "9.0.2",
			imageDigest: "sha256:787ef99db4b4706eb14d94ad389ca45f1c09bcdf740afecb01899bfbda63dc64",
			psVersion:   "9.0.2",
			zkParamsDir: zkDir,
			hostPort:    6300,
			lanHost:     "umbrel.local",
			ledger:      9,
			httpTimeout: 2 * time.Second,
		},
		disk: newDiskCache(zkDir),
		prob: newProber(proofURL, 2*time.Second),
	}
}

func getJSON(t *testing.T, h http.Handler, path string) (int, map[string]any, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	body, _ := io.ReadAll(rec.Body)
	var obj map[string]any
	if len(body) > 0 && (body[0] == '{' || body[0] == '[') {
		if err := json.Unmarshal(body, &obj); err != nil {
			t.Fatalf("json %s: %v body %s", path, err, body)
		}
	}
	return rec.Code, obj, body
}

func TestReady200IdlePool(t *testing.T) {
	mock := startMockProofServer(t, mockOpts{
		readyStatus: http.StatusOK,
		readyBody: readyPayload{
			Status:         "ok",
			JobsProcessing: 0,
			JobsPending:    0,
			JobCapacity:    10,
			Timestamp:      "2026-12-26T14:00:00Z",
		},
	})
	defer mock.Close()

	s := newTestServer(t, mock.URL, "")
	s.prob.probe()
	code, st, _ := getJSON(t, s.routes(), "/api/status")
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if st["state"] != "ready" {
		t.Fatalf("state %+v", st["state"])
	}
	if st["proof_server_version"] != "9.0.2" {
		t.Fatalf("version %+v", st["proof_server_version"])
	}
	ready, _ := st["ready"].(map[string]any)
	if ready["status"] != "ok" {
		t.Fatalf("ready %+v", ready)
	}
	if int(ready["jobCapacity"].(float64)) != 10 {
		t.Fatalf("capacity %+v", ready["jobCapacity"])
	}
	if st["ready_http_status"].(float64) != 200 {
		t.Fatalf("ready http %+v", st["ready_http_status"])
	}
	if st["job_queue_full"] == true {
		t.Fatal("idle pool must not be JobQueueFull")
	}
}

func TestReady503JobQueueFull(t *testing.T) {
	mock := startMockProofServer(t, mockOpts{
		readyStatus: http.StatusServiceUnavailable,
		readyBody: readyPayload{
			Status:         "busy",
			JobsProcessing: 2,
			JobsPending:    10,
			JobCapacity:    10,
			Timestamp:      "2026-12-26T14:00:01Z",
		},
	})
	defer mock.Close()

	s := newTestServer(t, mock.URL, "")
	s.prob.probe()
	code, st, raw := getJSON(t, s.routes(), "/api/status")
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if st["state"] != "busy" {
		t.Fatalf("state %+v body %s", st["state"], raw)
	}
	if st["job_queue_full"] != true {
		t.Fatalf("expected job_queue_full: %s", raw)
	}
	if st["ready_http_status"].(float64) != 503 {
		t.Fatalf("ready http %+v", st["ready_http_status"])
	}
	ready, _ := st["ready"].(map[string]any)
	if ready["status"] != "busy" {
		t.Fatalf("ready status %+v", ready["status"])
	}
	if int(ready["jobsPending"].(float64)) != 10 {
		t.Fatalf("pending %+v", ready["jobsPending"])
	}
	detail, _ := st["state_detail"].(string)
	if !strings.Contains(detail, "JobQueueFull") {
		t.Fatalf("detail should mention JobQueueFull: %s", detail)
	}
}

func TestVersionAndProofVersions(t *testing.T) {
	mock := startMockProofServer(t, mockOpts{
		readyStatus:   http.StatusOK,
		readyBody:     readyPayload{Status: "ok", JobCapacity: 10, Timestamp: "2026-12-26T14:00:00Z"},
		version:       "9.0.2",
		proofVersions: []string{"V2", "V3"},
	})
	defer mock.Close()

	s := newTestServer(t, mock.URL, "")
	s.prob.probe()
	_, st, _ := getJSON(t, s.routes(), "/api/status")
	if st["proof_server_version"] != "9.0.2" {
		t.Fatalf("version %+v", st["proof_server_version"])
	}
	vers, _ := st["proof_versions"].([]any)
	if len(vers) != 2 || vers[0] != "V2" || vers[1] != "V3" {
		t.Fatalf("proof_versions %+v", st["proof_versions"])
	}
}

func TestDiagnosticsBundleOmitsSecrets(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "pp.params"), []byte("public-zk-params-not-a-secret"), 0o644)

	mock := startMockProofServer(t, mockOpts{
		readyStatus:   http.StatusOK,
		readyBody:     readyPayload{Status: "ok", JobCapacity: 10, Timestamp: "2026-12-26T14:00:00Z"},
		version:       "9.0.2",
		proofVersions: []string{"V2", "V3"},
	})
	defer mock.Close()

	s := newTestServer(t, mock.URL, dir)
	s.prob.probe()

	req := httptest.NewRequest(http.MethodGet, "/api/diagnostics", nil)
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("content-type %q", ct)
	}
	if rec.Header().Get("Content-Disposition") == "" {
		t.Fatal("expected attachment filename")
	}
	body := rec.Body.String()
	lower := strings.ToLower(body)
	for _, bad := range []string{"aws_", "os.environ", "\"secret\"", "password", "private_key", "mnemonic"} {
		if strings.Contains(lower, bad) {
			t.Fatalf("diagnostics must not leak %q", bad)
		}
	}
	var bundle map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &bundle); err != nil {
		t.Fatal(err)
	}
	if bundle["dashboard_version"] != "0.1.2" {
		t.Fatalf("dashboard_version %+v", bundle["dashboard_version"])
	}
	if bundle["proof_server_version"] != "9.0.2" {
		t.Fatalf("proof_server_version %+v", bundle["proof_server_version"])
	}
	if _, ok := bundle["status"]; !ok {
		t.Fatal("missing status snapshot")
	}
	if _, ok := bundle["recent_log_lines"]; !ok {
		t.Fatal("missing recent_log_lines")
	}
	zk, _ := bundle["zk_params"].(map[string]any)
	if zk["available"] != true {
		t.Fatalf("zk_params %+v", zk)
	}
	if int(zk["file_count"].(float64)) != 1 {
		t.Fatalf("file_count %+v", zk["file_count"])
	}
}

func TestLogsEndpointAfterProbe(t *testing.T) {
	mock := startMockProofServer(t, mockOpts{
		readyStatus: http.StatusServiceUnavailable,
		readyBody: readyPayload{
			Status:         "busy",
			JobsProcessing: 2,
			JobsPending:    10,
			JobCapacity:    10,
		},
	})
	defer mock.Close()
	s := newTestServer(t, mock.URL, "")
	s.prob.probe()
	code, obj, raw := getJSON(t, s.routes(), "/api/logs")
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	lines, _ := obj["lines"].([]any)
	if len(lines) == 0 {
		t.Fatalf("expected probe log lines: %s", raw)
	}
	joined := ""
	for _, l := range lines {
		joined += l.(string) + "\n"
	}
	if !strings.Contains(joined, "JobQueueFull") {
		t.Fatalf("logs should mention JobQueueFull: %s", joined)
	}
}

func TestHomeServesConcept4Chrome(t *testing.T) {
	s := newTestServer(t, "http://127.0.0.1:1", t.TempDir())
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	html := rec.Body.String()
	for _, needle := range []string{
		"Midnight Proof Server",
		"#0B0B0D",
		"#18181B",
		"#FF4D2E",
		"#F7F7F5",
		"#A1A1AA",
		"Proving readiness",
		"Proof Versions",
		"Worker Queue",
		"ZK Params Cache",
		"Midnight.js and scripts",
		"Lace Local mode",
		"id=\"btnCopyLan\"",
		"id=\"btnCopyMidnightJs\"",
		"id=\"btnCopyHealth\"",
		"id=\"btnCopyLace\"",
		"id=\"btnCopyNetsh\"",
		"http://umbrel.local:6300",
		"httpClientProofProvider('http://umbrel.local:6300', zkConfigProvider)",
		"curl http://umbrel.local:6300/ready",
		"ssh -N -L 6300:localhost:6300",
		"netsh interface portproxy add v4tov4",
		"hardcodes",
		"never port-forward port 6300",
		"v0.1.2",
	} {
		if !strings.Contains(html, needle) {
			t.Fatalf("home missing %q", needle)
		}
	}
	if strings.Contains(html, "Connect Your Wallet") {
		t.Fatal("Home must not show the Connect Your Wallet card")
	}
	if strings.Contains(html, "class=\"card connect\"") {
		t.Fatal("Home must not include the connect card")
	}
	if strings.Contains(html, "fonts.googleapis.com") || strings.Contains(html, "cdn.jsdelivr.net") {
		t.Fatal("must not load remote fonts or CDN scripts")
	}
}

func TestEndpointsUseLanHostAndPort(t *testing.T) {
	s := newTestServer(t, "http://127.0.0.1:1", t.TempDir())
	s.cfg.lanHost = "192.168.4.20"
	s.cfg.hostPort = 6300
	st := s.buildStatus()
	ep := st.Endpoints
	wantLan := "http://192.168.4.20:6300"
	if ep.LANURL != wantLan {
		t.Fatalf("lan_url %q", ep.LANURL)
	}
	wantJS := "httpClientProofProvider('http://192.168.4.20:6300', zkConfigProvider)"
	if ep.MidnightJSSnippet != wantJS {
		t.Fatalf("midnight_js_snippet %q", ep.MidnightJSSnippet)
	}
	if ep.HealthCurl != "curl http://192.168.4.20:6300/ready" {
		t.Fatalf("health_curl %q", ep.HealthCurl)
	}
	if ep.LaceTunnel != "ssh -N -L 6300:localhost:6300 umbrel@192.168.4.20" {
		t.Fatalf("lace_tunnel %q", ep.LaceTunnel)
	}
	wantNetsh := "netsh interface portproxy add v4tov4 listenaddress=127.0.0.1 listenport=6300 connectaddress=192.168.4.20 connectport=6300"
	if ep.LaceNetsh != wantNetsh {
		t.Fatalf("lace_netsh %q", ep.LaceNetsh)
	}

	_, obj, raw := getJSON(t, s.routes(), "/api/status")
	endpoints, _ := obj["endpoints"].(map[string]any)
	if endpoints == nil {
		t.Fatalf("missing endpoints: %s", raw)
	}
	if endpoints["lan_url"] != wantLan {
		t.Fatalf("json lan_url %+v", endpoints["lan_url"])
	}
	if endpoints["midnight_js_snippet"] != wantJS {
		t.Fatalf("json midnight_js_snippet %+v", endpoints["midnight_js_snippet"])
	}
	if endpoints["health_curl"] != "curl http://192.168.4.20:6300/ready" {
		t.Fatalf("json health_curl %+v", endpoints["health_curl"])
	}
	if endpoints["lace_netsh"] != wantNetsh {
		t.Fatalf("json lace_netsh %+v", endpoints["lace_netsh"])
	}
}
