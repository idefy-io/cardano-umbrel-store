package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const diagnosticsLogMax = 256 * 1024

func (s *server) handleGetLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	lines := readLogTailLines(filepath.Join(s.cfg.dataDir, "logs", "amaru.ndjson"), apiLogTailMax)
	if lines == nil {
		lines = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"generated_at": time.Now().UTC().Format(time.RFC3339),
		"lines":        lines,
	})
}

func (s *server) handleGetDiagnostics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	st := s.buildStatus()
	files := map[string]any{}

	if raw, name, ok := readDiagnosticFile(filepath.Join(s.cfg.dataDir, "logs", "amaru.ndjson"), diagnosticsLogMax); ok {
		files[name] = raw
	}
	if raw, name, ok := readDiagnosticFile(filepath.Join(s.cfg.dataDir, ".idefy-bootstrap.log"), diagnosticsLogMax); ok {
		files[name] = raw
	}
	if obj, name, ok := readDiagnosticJSON(filepath.Join(s.cfg.dataDir, ".idefy-node-info.json")); ok {
		files[name] = obj
	}
	if obj, name, ok := readDiagnosticJSON(s.cfg.peersPath); ok {
		files[name] = obj
	}

	bundle := map[string]any{
		"generated_at":      time.Now().UTC().Format(time.RFC3339),
		"dashboard_version": s.cfg.dashVer,
		"status":            st,
		"files":             files,
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="idefy-amaru-diagnostics.json"`)
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(bundle)
}

func readDiagnosticFile(path string, maxBytes int) (string, string, bool) {
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return "", "", false
	}
	if maxBytes > 0 && len(b) > maxBytes {
		b = b[len(b)-maxBytes:]
	}
	return string(b), filepath.Base(path), true
}

func readDiagnosticJSON(path string) (any, string, bool) {
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return nil, "", false
	}
	var obj any
	if err := json.Unmarshal(b, &obj); err != nil {
		return strings.TrimSpace(string(b)), filepath.Base(path), true
	}
	return obj, filepath.Base(path), true
}
