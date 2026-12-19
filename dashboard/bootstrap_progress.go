package main

// v0.3.2: structured Mithril bootstrap progress with monotonic in-memory tracking.
//
// Dolos draws its Mithril progress with indicatif on stderr. Under Docker that
// stream is not a terminal, so v1.6.6 emits no progress at all there. The
// entrypoint (hooks/pre-start) therefore runs the bootstrap under a pseudo-TTY
// (util-linux "script", present in the dolos image) and records the typescript
// to <data dir>/.idefy-bootstrap.log, which this dashboard reads read-only.
//
// The typescript contains indicatif redraws separated by '\r', ANSI cursor and
// colour escapes, and spinner glyphs. We parse it into stable fields and keep a
// small ring of cleaned recent lines for an optional collapsed log drawer.
//
// v0.3.2: indicatif often paints two bars at once (download at 100% and a
// placeholder unpack bar at 0%). Re-parsing the last 512 KB from scratch on
// every /api/status poll made percent, phase and elapsed bounce. Stats are now
// stored per phase, unpack-at-0% is ignored until it has real progress, and a
// process-local tracker refuses regressions until a new bootstrap run (new
// inode, sustained truncate, or sustained restart).

import (
	"bytes"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

const (
	bootstrapLogName = ".idefy-bootstrap.log"
	bootstrapTailMax = 512 * 1024
	rawLogRingMax    = 40
	rawLogLineMax    = 200
)

type bootstrapProgress struct {
	Percent         *float64 `json:"percent"`
	DownloadedBytes *uint64  `json:"downloaded_bytes,omitempty"`
	DownloadedHuman string   `json:"downloaded_human,omitempty"`
	TotalBytes      *uint64  `json:"total_bytes,omitempty"`
	TotalHuman      string   `json:"total_human,omitempty"`
	FilesDone       *int64   `json:"files_done,omitempty"`
	FilesTotal      *int64   `json:"files_total,omitempty"`
	Phase           string   `json:"phase"`     // clean human phase label
	PhaseKey        string   `json:"phase_key"` // starting | verifying | downloading | unpacking | rebuilding | starting_node
	ElapsedSeconds  *int64   `json:"elapsed_seconds,omitempty"`
	ElapsedHuman    string   `json:"elapsed_human,omitempty"`
	RateHuman       string   `json:"rate_human,omitempty"`
	ETAHuman        string   `json:"eta_human,omitempty"`
	ETASeconds      *int64   `json:"eta_seconds,omitempty"`
	Source          string   `json:"source"` // mithril_log | snapshot_dir | none
	LogAvailable    bool     `json:"log_available"`
	Indeterminate   bool     `json:"indeterminate"`
	RawLogs         []string `json:"raw_logs"`
}

var (
	ansiCSI     = regexp.MustCompile("\\x1b\\[[0-9;?]*[ -/]*[@-~]")
	ansiOSC     = regexp.MustCompile("\\x1b\\][^\\x07\\x1b]*(?:\\x07|\\x1b\\\\)")
	ansiOther   = regexp.MustCompile("\\x1b[@-Z\\\\-_]")
	rePctBytes  = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*%\s+(\d+(?:\.\d+)?)\s*([KMGT]i?B|B)\s*/\s*(\d+(?:\.\d+)?)\s*([KMGT]i?B|B)`)
	reBytesPair = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*([KMGT]i?B|B)\s*/\s*(\d+(?:\.\d+)?)\s*([KMGT]i?B|B)`)
	reFiles     = regexp.MustCompile(`(\d+)\s*/\s*(\d+)\s+files\b`)
	reSlotPair  = regexp.MustCompile(`(\d+)\s*/\s*(\d+)\s+\S*\s*slots/s`)
	reElapsed   = regexp.MustCompile(`\[(\d+):(\d\d):(\d\d)\]`)
	reETA       = regexp.MustCompile(`\(eta:\s*([^)]+)\)`)
	reSpaces    = regexp.MustCompile(`[ \t]+`)
)

func stripANSI(s string) string {
	s = ansiOSC.ReplaceAllString(s, "")
	s = ansiCSI.ReplaceAllString(s, "")
	s = ansiOther.ReplaceAllString(s, "")
	return s
}

// cleanLogLine strips escapes, spinner glyphs and padding from one raw segment.
func cleanLogLine(s string) string {
	s = stripANSI(s)
	s = strings.Map(func(r rune) rune {
		switch {
		case r >= 0x2800 && r <= 0x28FF: // braille spinner frames
			return -1
		case r < 0x20 && r != '\t':
			return -1
		case r == 0x7f:
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
	if len(s) > rawLogLineMax {
		s = s[:rawLogLineMax]
	}
	return s
}

func isNoiseLine(s string) bool {
	if s == "" {
		return true
	}
	l := strings.ToLower(s)
	if strings.HasPrefix(l, "script started on") || strings.HasPrefix(l, "script done on") {
		return true
	}
	// Lines that carry no letters or digits (bar leftovers, separators).
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func parseSize(num, unit string) (uint64, bool) {
	f, err := strconv.ParseFloat(num, 64)
	if err != nil || f < 0 {
		return 0, false
	}
	mult := float64(1)
	switch strings.ToUpper(unit) {
	case "B":
	case "KB":
		mult = 1e3
	case "MB":
		mult = 1e6
	case "GB":
		mult = 1e9
	case "TB":
		mult = 1e12
	case "KIB":
		mult = 1 << 10
	case "MIB":
		mult = 1 << 20
	case "GIB":
		mult = 1 << 30
	case "TIB":
		mult = 1 << 40
	default:
		return 0, false
	}
	return uint64(f * mult), true
}

func fmtDurationHuman(sec int64) string {
	if sec < 0 {
		sec = 0
	}
	h := sec / 3600
	m := (sec % 3600) / 60
	s := sec % 60
	switch {
	case h > 0:
		return strconv.FormatInt(h, 10) + "h " + pad2(m) + "m"
	case m > 0:
		return strconv.FormatInt(m, 10) + "m " + pad2(s) + "s"
	default:
		return strconv.FormatInt(s, 10) + "s"
	}
}

func pad2(n int64) string {
	if n < 10 {
		return "0" + strconv.FormatInt(n, 10)
	}
	return strconv.FormatInt(n, 10)
}

var phaseRank = map[string]int{
	"starting": 0, "verifying": 1, "downloading": 2,
	"unpacking": 3, "rebuilding": 4, "starting_node": 5,
}

func phaseFor(line string) (string, string, bool) {
	l := strings.ToLower(line)
	switch {
	case strings.Contains(l, "bootstrap complete") || strings.Contains(l, "starting dolos daemon") || strings.Contains(l, "seeded wal"):
		return "starting_node", "Starting node", true
	case strings.Contains(l, "importing immutable") || strings.Contains(l, "immutable db import") || strings.Contains(l, "rebuild"):
		return "rebuilding", "Rebuilding ledger", true
	case strings.Contains(l, "unpack") || strings.Contains(l, "extract") || strings.Contains(l, "decompress") || strings.Contains(l, "restor"):
		return "unpacking", "Unpacking snapshot", true
	case strings.Contains(l, "download completed") || strings.Contains(l, "downloading immutable") || strings.Contains(l, "downloaded") || strings.Contains(l, "downloading snapshot") || strings.Contains(l, "resuming download"):
		return "downloading", "Downloading snapshot", true
	case strings.Contains(l, "validating cert") || strings.Contains(l, "certificate") || strings.Contains(l, "digests"):
		return "verifying", "Verifying certificate", true
	}
	return "", "", false
}

func phaseLabel(key string) string {
	switch key {
	case "starting_node":
		return "Starting node"
	case "rebuilding":
		return "Rebuilding ledger"
	case "unpacking":
		return "Unpacking snapshot"
	case "downloading":
		return "Downloading snapshot"
	case "verifying":
		return "Verifying certificate"
	default:
		return "Preparing bootstrap"
	}
}

type barStats struct {
	pct             *float64
	dlDone, dlTotal *uint64
	fDone, fTotal   *int64
}

func (b *barStats) empty() bool {
	if b == nil {
		return true
	}
	if b.pct != nil && *b.pct >= 0.5 {
		return false
	}
	if b.dlDone != nil && *b.dlDone > 0 {
		return false
	}
	if b.fDone != nil && *b.fDone > 0 {
		return false
	}
	return true
}

func cloneU64(p *uint64) *uint64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneI64(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneF64(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// readTail returns up to bootstrapTailMax bytes from the end of the file.
func readTail(path string, max int64) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return nil, false
	}
	start := int64(0)
	if fi.Size() > max {
		start = fi.Size() - max
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, false
	}
	b, err := io.ReadAll(io.LimitReader(f, max))
	if err != nil {
		return nil, false
	}
	return b, true
}

// splitLogSegments splits on carriage returns and newlines (indicatif redraws use CR).
func splitLogSegments(b []byte) []string {
	parts := bytes.FieldsFunc(b, func(r rune) bool { return r == '\r' || r == '\n' })
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, string(p))
	}
	return out
}

func barFor(bars map[string]*barStats, key string) *barStats {
	if key == "" {
		key = "starting"
	}
	b := bars[key]
	if b == nil {
		b = &barStats{}
		bars[key] = b
	}
	return b
}

func applyBarNumbers(bar *barStats, line string) {
	if m := rePctBytes.FindStringSubmatch(line); m != nil {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			bar.pct = &v
		}
		if d, ok := parseSize(m[2], m[3]); ok {
			bar.dlDone = &d
		}
		if t, ok := parseSize(m[4], m[5]); ok && t > 0 {
			bar.dlTotal = &t
		}
	} else if m := reBytesPair.FindStringSubmatch(line); m != nil && !strings.Contains(line, "slots/s") {
		if d, ok := parseSize(m[1], m[2]); ok {
			bar.dlDone = &d
		}
		if t, ok := parseSize(m[3], m[4]); ok && t > 0 {
			bar.dlTotal = &t
		}
	}
	if m := reFiles.FindStringSubmatch(line); m != nil {
		d, _ := strconv.ParseInt(m[1], 10, 64)
		t, _ := strconv.ParseInt(m[2], 10, 64)
		if t > 0 {
			bar.fDone, bar.fTotal = &d, &t
		}
	}
}

func pickReportedPhase(highest string, bars map[string]*barStats) string {
	key := highest
	if key == "" {
		key = "starting"
	}
	// Dual-bar PTY output paints a 0% unpack/restore bar beside a completed
	// download. That is not a real phase advance until unpack has progress.
	if key == "unpacking" && bars["unpacking"].empty() && !bars["downloading"].empty() {
		return "downloading"
	}
	if key == "rebuilding" && bars["rebuilding"].empty() && !bars["unpacking"].empty() {
		return "unpacking"
	}
	return key
}

func applyBarToProgress(p *bootstrapProgress, bar *barStats) {
	if bar == nil {
		return
	}
	switch {
	case bar.fTotal != nil && *bar.fTotal > 0:
		pct := float64(*bar.fDone) / float64(*bar.fTotal) * 100
		p.Percent = &pct
		p.FilesDone, p.FilesTotal = bar.fDone, bar.fTotal
	case bar.pct != nil:
		v := *bar.pct
		p.Percent = &v
	case bar.dlDone != nil && bar.dlTotal != nil && *bar.dlTotal > 0:
		v := float64(*bar.dlDone) / float64(*bar.dlTotal) * 100
		p.Percent = &v
	}
	if bar.dlDone != nil {
		p.DownloadedBytes = bar.dlDone
		p.DownloadedHuman = humanBytes(*bar.dlDone)
	}
	if bar.dlTotal != nil {
		p.TotalBytes = bar.dlTotal
		p.TotalHuman = humanBytes(*bar.dlTotal)
	}
}

// parseBootstrapLog walks the log in order. Numeric progress is stored per
// phase so a 0% unpack bar cannot clobber a 100% download bar in the same
// 512 KB tail. A line without progress numbers never clears last-known stats.
func parseBootstrapLog(b []byte) bootstrapProgress {
	p := bootstrapProgress{Phase: "Preparing bootstrap", PhaseKey: "starting", Source: "mithril_log", LogAvailable: true, RawLogs: []string{}}
	ring := make([]string, 0, rawLogRingMax)
	lastRaw := ""
	bars := map[string]*barStats{}
	barKey := "starting"
	var importDone, importTotal int64
	haveImport := false
	var logElapsed *int64
	etaFromLog := ""

	for _, seg := range splitLogSegments(b) {
		line := cleanLogLine(seg)
		if isNoiseLine(line) {
			continue
		}
		if line != lastRaw && !strings.Contains(line, " 0/0 files") && !containsStr(ring, line) {
			lastRaw = line
			ring = append(ring, line)
			if len(ring) > rawLogRingMax {
				ring = ring[len(ring)-rawLogRingMax:]
			}
		}
		if m := reElapsed.FindStringSubmatch(line); m != nil {
			h, _ := strconv.ParseInt(m[1], 10, 64)
			mi, _ := strconv.ParseInt(m[2], 10, 64)
			s, _ := strconv.ParseInt(m[3], 10, 64)
			e := h*3600 + mi*60 + s
			if logElapsed == nil || e > *logElapsed {
				logElapsed = &e
			}
		}
		if key, label, ok := phaseFor(line); ok {
			barKey = key
			// Phases only move forward (indicatif redraws two bars, so older cert
			// validation lines keep reappearing after the download has started).
			if phaseRank[key] >= phaseRank[p.PhaseKey] {
				p.PhaseKey, p.Phase = key, label
			}
		}
		applyBarNumbers(barFor(bars, barKey), line)
		if m := reFiles.FindStringSubmatch(line); m != nil {
			d, _ := strconv.ParseInt(m[1], 10, 64)
			t, _ := strconv.ParseInt(m[2], 10, 64)
			if t > 0 && d > 0 && (p.PhaseKey == "starting" || p.PhaseKey == "verifying") {
				p.PhaseKey, p.Phase = "downloading", "Downloading snapshot"
				barKey = "downloading"
			}
		}
		if strings.Contains(strings.ToLower(line), "importing immutable") {
			if m := reSlotPair.FindStringSubmatch(line); m != nil {
				importDone, _ = strconv.ParseInt(m[1], 10, 64)
				importTotal, _ = strconv.ParseInt(m[2], 10, 64)
				haveImport = importTotal > 0
			}
			if m := reETA.FindStringSubmatch(line); m != nil {
				etaFromLog = strings.TrimSpace(m[1])
			}
		}
	}
	p.RawLogs = ring
	p.PhaseKey = pickReportedPhase(p.PhaseKey, bars)
	p.Phase = phaseLabel(p.PhaseKey)

	switch {
	case (p.PhaseKey == "rebuilding" || p.PhaseKey == "starting_node") && haveImport:
		pct := float64(importDone) / float64(importTotal) * 100
		p.Percent = &pct
		if etaFromLog != "" {
			p.ETAHuman = etaFromLog
		}
		applyBarToProgress(&p, bars[p.PhaseKey])
		if p.Percent != nil && haveImport {
			pct := float64(importDone) / float64(importTotal) * 100
			p.Percent = &pct
		}
	default:
		applyBarToProgress(&p, bars[p.PhaseKey])
		// Keep the largest byte total we saw on any bar so 0 B unpack cannot
		// wipe a completed download size from the headline pair.
		if p.DownloadedBytes == nil || (p.DownloadedBytes != nil && *p.DownloadedBytes == 0) {
			for _, k := range []string{"downloading", "unpacking", "rebuilding"} {
				if b := bars[k]; b != nil && b.dlDone != nil && *b.dlDone > 0 {
					p.DownloadedBytes = b.dlDone
					p.DownloadedHuman = humanBytes(*b.dlDone)
					break
				}
			}
		}
		if p.TotalBytes == nil {
			for _, k := range []string{"downloading", "unpacking", "rebuilding"} {
				if b := bars[k]; b != nil && b.dlTotal != nil && *b.dlTotal > 0 {
					p.TotalBytes = b.dlTotal
					p.TotalHuman = humanBytes(*b.dlTotal)
					break
				}
			}
		}
	}
	if logElapsed != nil {
		p.ElapsedSeconds = logElapsed
	}
	if p.Percent != nil {
		v := *p.Percent
		if v > 100 {
			v = 100
		}
		if v < 0 {
			v = 0
		}
		p.Percent = &v
	}
	return p
}

// mergeBootstrapProgress is the pure monotonic merge: phase, percent, elapsed
// and downloaded bytes never move backwards on the same bootstrap run.
func mergeBootstrapProgress(prev, cur bootstrapProgress) bootstrapProgress {
	if prev.PhaseKey == "" && prev.Percent == nil && prev.ElapsedSeconds == nil && prev.DownloadedBytes == nil {
		return cur
	}
	out := cur

	if phaseRank[prev.PhaseKey] > phaseRank[cur.PhaseKey] {
		logs, logAv, src := cur.RawLogs, cur.LogAvailable, cur.Source
		out = prev
		out.RawLogs = logs
		out.LogAvailable = logAv
		if src != "" {
			out.Source = src
		}
		if cur.ElapsedSeconds != nil && (out.ElapsedSeconds == nil || *cur.ElapsedSeconds > *out.ElapsedSeconds) {
			out.ElapsedSeconds = cloneI64(cur.ElapsedSeconds)
			out.ElapsedHuman = fmtDurationHuman(*out.ElapsedSeconds)
		}
		return out
	}

	// Phantom phase advance: 100% download -> 0% unpack/restore in the same tail.
	if phaseRank[cur.PhaseKey] > phaseRank[prev.PhaseKey] {
		curPct, prevPct := 0.0, 0.0
		if cur.Percent != nil {
			curPct = *cur.Percent
		}
		if prev.Percent != nil {
			prevPct = *prev.Percent
		}
		phantom := prevPct >= 99 && curPct < 1 && (cur.PhaseKey == "unpacking" || cur.PhaseKey == "rebuilding")
		if phantom {
			logs, logAv := cur.RawLogs, cur.LogAvailable
			out = prev
			out.RawLogs = logs
			out.LogAvailable = logAv
			if cur.ElapsedSeconds != nil && (out.ElapsedSeconds == nil || *cur.ElapsedSeconds > *out.ElapsedSeconds) {
				out.ElapsedSeconds = cloneI64(cur.ElapsedSeconds)
				out.ElapsedHuman = fmtDurationHuman(*out.ElapsedSeconds)
			}
			return out
		}
	}

	if prev.PhaseKey == cur.PhaseKey && prev.Percent != nil {
		if out.Percent == nil || *out.Percent < *prev.Percent {
			out.Percent = cloneF64(prev.Percent)
		}
	}
	if prev.ElapsedSeconds != nil && (out.ElapsedSeconds == nil || *out.ElapsedSeconds < *prev.ElapsedSeconds) {
		out.ElapsedSeconds = cloneI64(prev.ElapsedSeconds)
	}
	if out.ElapsedSeconds != nil {
		out.ElapsedHuman = fmtDurationHuman(*out.ElapsedSeconds)
	}
	if prev.DownloadedBytes != nil && (out.DownloadedBytes == nil || *out.DownloadedBytes < *prev.DownloadedBytes) {
		out.DownloadedBytes = cloneU64(prev.DownloadedBytes)
		out.DownloadedHuman = humanBytes(*out.DownloadedBytes)
	}
	if prev.TotalBytes != nil && (out.TotalBytes == nil || *out.TotalBytes == 0) {
		out.TotalBytes = cloneU64(prev.TotalBytes)
		out.TotalHuman = humanBytes(*out.TotalBytes)
	}
	if prev.FilesDone != nil && (out.FilesDone == nil || *out.FilesDone < *prev.FilesDone) {
		out.FilesDone = cloneI64(prev.FilesDone)
	}
	if prev.FilesTotal != nil && (out.FilesTotal == nil || *out.FilesTotal == 0) {
		out.FilesTotal = cloneI64(prev.FilesTotal)
	}
	return out
}

func fileIdent(path string) (ino uint64, size int64, ok bool) {
	if path == "" {
		return 0, 0, false
	}
	fi, err := os.Stat(path)
	if err != nil {
		return 0, 0, false
	}
	size = fi.Size()
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Ino, size, true
	}
	return 0, size, true
}

// bootstrapTracker holds last-known-good progress across /api/status polls.
type bootstrapTracker struct {
	mu            sync.Mutex
	inode         uint64
	size          int64
	prev          bootstrapProgress
	have          bool
	restartStreak int
}

func (t *bootstrapTracker) Reset() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.inode = 0
	t.size = 0
	t.prev = bootstrapProgress{}
	t.have = false
	t.restartStreak = 0
}

// Apply merges cur into the in-memory snapshot. same-run regressions are
// rejected. A new inode, a shorter file (rewritten log), or three consecutive
// polls that look like a fresh start (phase starting + ~0%) reset the snapshot.
func (t *bootstrapTracker) Apply(path string, cur bootstrapProgress) bootstrapProgress {
	if t == nil {
		return cur
	}
	ino, size, identOK := fileIdent(path)
	t.mu.Lock()
	defer t.mu.Unlock()

	sameRun := t.have
	if identOK {
		if t.inode != 0 && ino != t.inode {
			sameRun = false
		}
		// The Mithril typescript only grows. A shorter file is a new run
		// (entrypoint rewrite) or a test fixture swap — not a 512 KB tail slide.
		if t.size > 0 && size < t.size {
			sameRun = false
		}
		// Whole-file parse (log still under the 512 KB window) that moved
		// backwards in phase cannot be a sliding tail: the complete log is
		// a different bootstrap run / fixture.
		if sameRun && t.have && size < bootstrapTailMax && phaseRank[cur.PhaseKey] < phaseRank[t.prev.PhaseKey] {
			sameRun = false
		}
		if sameRun && size > t.size {
			t.size = size
		}
		if !sameRun {
			t.inode, t.size = ino, size
		} else if t.inode == 0 {
			t.inode, t.size = ino, size
		}
	}

	if sameRun && t.have && phaseRank[t.prev.PhaseKey] >= phaseRank["downloading"] {
		curStart := cur.PhaseKey == "starting" || cur.PhaseKey == ""
		curLow := cur.Percent == nil || *cur.Percent < 1
		if curStart && curLow {
			t.restartStreak++
			if t.restartStreak >= 3 {
				sameRun = false
			}
		} else {
			t.restartStreak = 0
		}
	} else {
		t.restartStreak = 0
	}

	if !sameRun || !t.have {
		t.prev = cur
		t.have = true
		if !sameRun {
			t.restartStreak = 0
		}
		return cur
	}
	merged := mergeBootstrapProgress(t.prev, cur)
	t.prev = merged
	return merged
}

func containsStr(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
