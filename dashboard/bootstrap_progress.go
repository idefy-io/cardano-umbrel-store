package main

// v0.3.1: structured Mithril bootstrap progress.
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

import (
	"bytes"
	"io"
	"os"
	// path joined by caller
	"regexp"
	"strconv"
	"strings"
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

func phaseFor(line string) (string, string, bool) {
	l := strings.ToLower(line)
	switch {
	case strings.Contains(l, "bootstrap complete") || strings.Contains(l, "starting dolos daemon") || strings.Contains(l, "seeded wal"):
		return "starting_node", "Starting node", true
	case strings.Contains(l, "importing immutable") || strings.Contains(l, "immutable db import") || strings.Contains(l, "rebuild"):
		return "rebuilding", "Rebuilding ledger", true
	case strings.Contains(l, "unpack") || strings.Contains(l, "extract") || strings.Contains(l, "decompress"):
		return "unpacking", "Unpacking snapshot", true
	case strings.Contains(l, "download completed") || strings.Contains(l, "downloading immutable") || strings.Contains(l, "downloaded") || strings.Contains(l, "downloading snapshot") || strings.Contains(l, "resuming download"):
		return "downloading", "Downloading snapshot", true
	case strings.Contains(l, "validating cert") || strings.Contains(l, "certificate") || strings.Contains(l, "digests"):
		return "verifying", "Verifying certificate", true
	}
	return "", "", false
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

// parseBootstrapLog walks the log in order. Numeric progress is sticky: a line
// without progress numbers (noise such as "-- Decode relay command", cert
// hashes, spinner redraws) never clears the last known good stats.
func parseBootstrapLog(b []byte) bootstrapProgress {
	p := bootstrapProgress{Phase: "Preparing bootstrap", PhaseKey: "starting", Source: "mithril_log", LogAvailable: true, RawLogs: []string{}}
	ring := make([]string, 0, rawLogRingMax)
	lastRaw := ""
	var dlDone, dlTotal *uint64
	var fDone, fTotal *int64
	var pctDownload *float64
	var importDone, importTotal int64
	haveImport := false
	phaseRank := map[string]int{"starting": 0, "verifying": 1, "downloading": 2, "unpacking": 3, "rebuilding": 4, "starting_node": 5}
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
			logElapsed = &e
		}
		if key, label, ok := phaseFor(line); ok {
			// Phases only move forward (indicatif redraws two bars, so older cert
			// validation lines keep reappearing after the download has started).
			if phaseRank[key] >= phaseRank[p.PhaseKey] {
				p.PhaseKey, p.Phase = key, label
			}
		}
		if m := rePctBytes.FindStringSubmatch(line); m != nil {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil {
				pctDownload = &v
			}
			if d, ok := parseSize(m[2], m[3]); ok {
				dlDone = &d
			}
			if t, ok := parseSize(m[4], m[5]); ok && t > 0 {
				dlTotal = &t
			}
		} else if m := reBytesPair.FindStringSubmatch(line); m != nil && !strings.Contains(line, "slots/s") {
			if d, ok := parseSize(m[1], m[2]); ok {
				dlDone = &d
			}
			if t, ok := parseSize(m[3], m[4]); ok && t > 0 {
				dlTotal = &t
			}
			pctDownload = nil
		}
		if m := reFiles.FindStringSubmatch(line); m != nil {
			d, _ := strconv.ParseInt(m[1], 10, 64)
			t, _ := strconv.ParseInt(m[2], 10, 64)
			if t > 0 {
				fDone, fTotal = &d, &t
			}
			if t > 0 && d > 0 && (p.PhaseKey == "starting" || p.PhaseKey == "verifying") {
				p.PhaseKey, p.Phase = "downloading", "Downloading snapshot"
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

	switch {
	case (p.PhaseKey == "rebuilding" || p.PhaseKey == "starting_node") && haveImport:
		pct := float64(importDone) / float64(importTotal) * 100
		p.Percent = &pct
		if etaFromLog != "" {
			p.ETAHuman = etaFromLog
		}
	case fTotal != nil:
		pct := float64(*fDone) / float64(*fTotal) * 100
		p.Percent = &pct
		p.FilesDone, p.FilesTotal = fDone, fTotal
	case pctDownload != nil:
		v := *pctDownload
		p.Percent = &v
	case dlDone != nil && dlTotal != nil && *dlTotal > 0:
		v := float64(*dlDone) / float64(*dlTotal) * 100
		p.Percent = &v
	}
	if dlDone != nil {
		p.DownloadedBytes = dlDone
		p.DownloadedHuman = humanBytes(*dlDone)
	}
	if dlTotal != nil {
		p.TotalBytes = dlTotal
		p.TotalHuman = humanBytes(*dlTotal)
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

func containsStr(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
