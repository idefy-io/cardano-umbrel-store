package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	sampleMax   = 60
	logLineMax  = 200
	logLineSize = 400
	probeEvery  = 2 * time.Second
)

type readyPayload struct {
	Status         string `json:"status"`
	JobsProcessing int    `json:"jobsProcessing"`
	JobsPending    int    `json:"jobsPending"`
	JobCapacity    int    `json:"jobCapacity"`
	Timestamp      string `json:"timestamp"`
}

type healthPayload struct {
	Status    string `json:"status"`
	Timestamp string `json:"timestamp"`
}

type probeSample struct {
	At             string `json:"at"`
	OK             bool   `json:"ok"`
	Busy           bool   `json:"busy"`
	HTTPStatus     int    `json:"http_status"`
	LatencyMS      int64  `json:"latency_ms"`
	JobsProcessing int    `json:"jobs_processing"`
	JobsPending    int    `json:"jobs_pending"`
	JobCapacity    int    `json:"job_capacity"`
	Error          string `json:"error,omitempty"`
}

type probeSnapshot struct {
	Version        string        `json:"version"`
	ProofVersions  []string      `json:"proof_versions"`
	Health         healthPayload `json:"health"`
	Ready          readyPayload  `json:"ready"`
	ReadyHTTP      int           `json:"ready_http_status"`
	HealthHTTP     int           `json:"health_http_status"`
	LatencyMS      *int64        `json:"latency_ms"`
	Reachable      bool          `json:"reachable"`
	Busy           bool          `json:"busy"`
	JobQueueFull   bool          `json:"job_queue_full"`
	ProbedAt       string        `json:"probed_at"`
	Error          string        `json:"error,omitempty"`
	Samples        []probeSample `json:"samples"`
	RecentLogLines []string      `json:"recent_log_lines"`
}

type prober struct {
	base   string
	client *http.Client

	mu      sync.Mutex
	snap    probeSnapshot
	samples []probeSample
	logs    []string
}

func newProber(base string, timeout time.Duration) *prober {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return &prober{
		base: strings.TrimRight(strings.TrimSpace(base), "/"),
		client: &http.Client{
			Timeout: timeout,
		},
		snap: probeSnapshot{
			ProofVersions:  []string{},
			Samples:        []probeSample{},
			RecentLogLines: []string{},
		},
	}
}

func (p *prober) loop(ctx context.Context) {
	p.probe()
	tick := time.NewTicker(probeEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			p.probe()
		}
	}
}

func (p *prober) snapshot() probeSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.snap
	out.Samples = append([]probeSample(nil), p.samples...)
	out.RecentLogLines = append([]string(nil), p.logs...)
	if out.ProofVersions == nil {
		out.ProofVersions = []string{}
	}
	return out
}

func (p *prober) logf(format string, args ...any) {
	line := time.Now().UTC().Format(time.RFC3339) + "  " + fmt.Sprintf(format, args...)
	if len(line) > logLineSize {
		line = line[:logLineSize]
	}
	p.logs = append(p.logs, line)
	if len(p.logs) > logLineMax {
		p.logs = p.logs[len(p.logs)-logLineMax:]
	}
}

func (p *prober) probe() {
	now := time.Now().UTC()
	snap := probeSnapshot{
		ProofVersions: []string{},
		ProbedAt:      now.Format(time.RFC3339),
	}

	ver, verErr := p.getText("/version")
	if verErr != nil {
		snap.Error = verErr.Error()
	} else {
		snap.Version = strings.TrimSpace(ver)
	}

	var versions []string
	code, err := p.getJSON("/proof-versions", &versions)
	if err == nil && code == http.StatusOK {
		snap.ProofVersions = versions
	}

	var health healthPayload
	hCode, hErr := p.getJSON("/health", &health)
	snap.HealthHTTP = hCode
	if hErr == nil {
		snap.Health = health
	}

	started := time.Now()
	var ready readyPayload
	rCode, rErr := p.getJSON("/ready", &ready)
	lat := time.Since(started).Milliseconds()
	if lat < 0 {
		lat = 0
	}
	snap.LatencyMS = &lat
	snap.ReadyHTTP = rCode
	snap.Ready = ready

	sample := probeSample{
		At:         now.Format(time.RFC3339Nano),
		HTTPStatus: rCode,
		LatencyMS:  lat,
	}

	switch {
	case rErr != nil && rCode == 0:
		snap.Reachable = false
		if snap.Error == "" {
			snap.Error = rErr.Error()
		}
		sample.Error = rErr.Error()
	case rCode == http.StatusOK:
		snap.Reachable = true
		sample.OK = true
		sample.JobsProcessing = ready.JobsProcessing
		sample.JobsPending = ready.JobsPending
		sample.JobCapacity = ready.JobCapacity
	case rCode == http.StatusServiceUnavailable:
		snap.Reachable = true
		snap.Busy = true
		snap.JobQueueFull = true
		sample.Busy = true
		sample.JobsProcessing = ready.JobsProcessing
		sample.JobsPending = ready.JobsPending
		sample.JobCapacity = ready.JobCapacity
		if snap.Error == "" {
			snap.Error = "JobQueueFull"
		}
	default:
		snap.Reachable = hCode == http.StatusOK || verErr == nil
		if rErr != nil {
			sample.Error = rErr.Error()
			if snap.Error == "" {
				snap.Error = rErr.Error()
			}
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.samples = append(p.samples, sample)
	if len(p.samples) > sampleMax {
		p.samples = p.samples[len(p.samples)-sampleMax:]
	}

	switch {
	case sample.OK:
		p.logf("ready %d  %dms  processing=%d pending=%d capacity=%d  version=%s",
			rCode, lat, ready.JobsProcessing, ready.JobsPending, ready.JobCapacity, snap.Version)
	case sample.Busy:
		p.logf("ready %d  %dms  JobQueueFull  processing=%d pending=%d capacity=%d",
			rCode, lat, ready.JobsProcessing, ready.JobsPending, ready.JobCapacity)
	default:
		errMsg := snap.Error
		if errMsg == "" {
			errMsg = "unreachable"
		}
		p.logf("probe failed  ready_http=%d  health_http=%d  %s", rCode, hCode, errMsg)
	}

	snap.Samples = append([]probeSample(nil), p.samples...)
	snap.RecentLogLines = append([]string(nil), p.logs...)
	p.snap = snap
}

func (p *prober) getText(path string) (string, error) {
	req, err := http.NewRequest(http.MethodGet, p.base+path, nil)
	if err != nil {
		return "", err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return strings.TrimSpace(string(b)), fmt.Errorf("%s: HTTP %d", path, resp.StatusCode)
	}
	return string(b), nil
}

func (p *prober) getJSON(path string, dest any) (int, error) {
	req, err := http.NewRequest(http.MethodGet, p.base+path, nil)
	if err != nil {
		return 0, err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return resp.StatusCode, err
	}
	if len(b) == 0 {
		return resp.StatusCode, fmt.Errorf("%s: empty body", path)
	}
	if err := json.Unmarshal(b, dest); err != nil {
		return resp.StatusCode, fmt.Errorf("%s: %w", path, err)
	}
	return resp.StatusCode, nil
}
