package main

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

const AppVersion = "0.1.2"

func resolvedAppVersion() string {
	if v := strings.TrimSpace(os.Getenv("APP_VERSION")); v != "" {
		return v
	}
	return AppVersion
}

//go:embed web
var webFS embed.FS

func main() {
	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = "3203"
	}
	dataDir := strings.TrimSpace(os.Getenv("DATA_DIR"))
	if dataDir == "" {
		dataDir = "/data"
	}

	settings := NewSettingsStore(dataDir)
	tracker := NewTracker(settings)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	tracker.Start(ctx)

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		st := tracker.SnapshotStatus()
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"appVersion": resolvedAppVersion(),
			"mode":       st.Mode,
			"network":    st.Network,
			"transport":  st.Transport,
			"connected":  st.Connected,
			"bestBlock":  st.BestBlock,
		})
	})
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, tracker.SnapshotStatus())
	})
	mux.HandleFunc("/api/blocks", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, tracker.SnapshotBlocks())
	})
	mux.HandleFunc("/api/committee", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, tracker.SnapshotCommittee())
	})
	mux.HandleFunc("/api/settings", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, settings.GetPublic())
		case http.MethodPost:
			var req UpdateSettingsRequest
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
			if err := dec.Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
				return
			}
			pub, err := settings.Update(req)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			tracker.Reload()
			writeJSON(w, http.StatusOK, pub)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})

	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		log.Fatalf("embed web fs: %v", err)
	}
	fileServer := http.FileServer(http.FS(sub))
	mux.Handle("/", fileServer)

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	log.Printf("IDEFY Midnight Network Watch v%s listening on :%s (dataDir=%s)", resolvedAppVersion(), port, dataDir)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("listen: %v", err)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
