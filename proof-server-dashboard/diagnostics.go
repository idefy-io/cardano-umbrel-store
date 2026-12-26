package main

import (
	"encoding/json"
	"net/http"
	"time"
)

func (s *server) handleGetLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	st := s.buildStatus()
	lines := st.RecentLogLines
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
	bundle := map[string]any{
		"generated_at":         time.Now().UTC().Format(time.RFC3339),
		"dashboard_version":    s.cfg.dashVer,
		"proof_server_version": st.ProofServerVersion,
		"proof_server_image":   st.Image,
		"proof_server_digest":  st.ImageDigest,
		"ledger":               st.Ledger,
		"status":               st,
		"recent_log_lines":     st.RecentLogLines,
		"samples":              st.Samples,
		"zk_params":            st.ZKParams,
		"proof_versions":       st.ProofVersions,
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="idefy-midnight-proof-server-diagnostics.json"`)
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(bundle)
}
