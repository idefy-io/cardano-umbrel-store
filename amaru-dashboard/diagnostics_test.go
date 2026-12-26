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
)

func TestDiagnosticsBundleOmitsEnvAndIncludesFiles(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "logs"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "logs", "amaru.ndjson"), []byte(`{"fields":{"message":"tip.adopt","slot":1,"block_height":1},"level":"INFO"}`+"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, ".idefy-bootstrap.log"), []byte("bootstrap completed at epoch 650\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, ".idefy-node-info.json"), []byte(`{"network":"mainnet","phase":"running"}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "peers-snapshot.json"), []byte(`{"collectedAt":"2026-12-26T00:00:00Z","source":"ss","peers":[]}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, ".idefy-bootstrap-complete"), []byte("ok"), 0o644)

	s := &server{
		cfg: config{
			port:       "0",
			network:    "mainnet",
			dashVer:    "0.4.0",
			dataDir:    dir,
			peersPath:  filepath.Join(dir, "peers-snapshot.json"),
			listenPort: 3001,
			p2pAddr:    "127.0.0.1:1",
			hostP2P:    30002,
			budgetGB:   30,
		},
		disk: newDiskCache(dir, 30),
		logs: newLogTailer(filepath.Join(dir, "logs", "amaru.ndjson")),
	}
	s.logs.scan(false)

	req := httptest.NewRequest(http.MethodGet, "/api/diagnostics", nil)
	rec := httptest.NewRecorder()
	s.handleGetDiagnostics(rec, req)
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
	if strings.Contains(body, "AWS_") || strings.Contains(body, "os.Environ") || strings.Contains(strings.ToLower(body), "secret") {
		t.Fatalf("diagnostics must not leak env/secrets: %s", body[:min(len(body), 400)])
	}
	var bundle map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &bundle); err != nil {
		t.Fatal(err)
	}
	if bundle["dashboard_version"] != "0.4.0" {
		t.Fatalf("version %+v", bundle["dashboard_version"])
	}
	files, _ := bundle["files"].(map[string]any)
	for _, name := range []string{"amaru.ndjson", ".idefy-bootstrap.log", ".idefy-node-info.json", "peers-snapshot.json"} {
		if _, ok := files[name]; !ok {
			t.Fatalf("missing file %s in %+v", name, files)
		}
	}
	if _, ok := bundle["status"]; !ok {
		t.Fatal("missing status snapshot")
	}
}

func TestLogsEndpointReturnsTail(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "logs"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "logs", "amaru.ndjson"), []byte("one\ntwo\nthree\n"), 0o644)
	s := &server{
		cfg:  config{dataDir: dir, dashVer: "0.4.0"},
		logs: newLogTailer(filepath.Join(dir, "logs", "amaru.ndjson")),
		disk: newDiskCache(dir, 30),
	}
	req := httptest.NewRequest(http.MethodGet, "/api/logs", nil)
	rec := httptest.NewRecorder()
	s.handleGetLogs(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	b, _ := io.ReadAll(rec.Body)
	if !strings.Contains(string(b), "three") {
		t.Fatalf("tail: %s", b)
	}
}
