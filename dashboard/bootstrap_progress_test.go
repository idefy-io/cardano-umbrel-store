package main

import (
	"os"
	"path/filepath"
	"testing"
)

func f64(v float64) *float64 { return &v }
func u64(v uint64) *uint64   { return &v }
func i64(v int64) *int64     { return &v }

const twentyGiB = uint64(20) << 30

func TestParseBootstrapLog_DualBarDoesNotPreferEmptyUnpack(t *testing.T) {
	// Live v0.3.1 recording: download bar at 100% of 20.74 GB sits in the same
	// 512 KB tail as a placeholder unpack/restore bar at 0% / 0 B / 2s elapsed.
	raw := []byte("" +
		"\r\x1b[2K [00:00:38] 100.0% 20.74 GiB / 20.74 GiB downloading snapshot\r" +
		"\x1b[2K [00:00:02] 0.0% 0 B / 20.74 GiB Restoring snapshot Unpacking archive\r")
	p := parseBootstrapLog(raw)
	if p.PhaseKey != "downloading" {
		t.Fatalf("phase_key=%q want downloading (empty unpack bar must not win)", p.PhaseKey)
	}
	if p.Phase != "Downloading snapshot" {
		t.Fatalf("phase=%q", p.Phase)
	}
	if p.Percent == nil || *p.Percent < 99.5 {
		t.Fatalf("percent=%v want ~100", p.Percent)
	}
	if p.ElapsedSeconds == nil || *p.ElapsedSeconds != 38 {
		t.Fatalf("elapsed=%v want 38 (max of both bars, not unpack's 2s)", p.ElapsedSeconds)
	}
	if p.DownloadedBytes == nil || *p.DownloadedBytes < 20<<30 {
		t.Fatalf("downloaded=%v want ~20.74 GiB, not 0 B", p.DownloadedBytes)
	}
}

func TestParseBootstrapLog_UnpackWinsOnceItHasProgress(t *testing.T) {
	raw := []byte("" +
		"\r [00:00:38] 100.0% 20.74 GiB / 20.74 GiB downloading snapshot\r" +
		"\r [00:01:10] 12.5% 2.59 GiB / 20.74 GiB Unpacking archive\r")
	p := parseBootstrapLog(raw)
	if p.PhaseKey != "unpacking" {
		t.Fatalf("phase_key=%q want unpacking", p.PhaseKey)
	}
	if p.Percent == nil || *p.Percent < 12 || *p.Percent > 13 {
		t.Fatalf("percent=%v want 12.5", p.Percent)
	}
	if p.ElapsedSeconds == nil || *p.ElapsedSeconds != 70 {
		t.Fatalf("elapsed=%v want 70", p.ElapsedSeconds)
	}
}

func TestParseBootstrapLog_DownloadFilesStillStickyAgainstCertNoise(t *testing.T) {
	raw := []byte("" +
		"Script started on 2026-12-19 12:40:10-07:00 [COMMAND=\"dolos bootstrap mithril\"]\r" +
		" [00:01:42] ########>------------------------------- 4866/6573 files downloading immutable files\r" +
		"-- Decode relay command\r" +
		" [00:01:43] validating cert: 44c9e8225a3ff0bccb379e96aa8b54effa7d8199ede1c6350bd4c24dd9a89a86\r")
	p := parseBootstrapLog(raw)
	if p.PhaseKey != "downloading" {
		t.Fatalf("phase_key=%q", p.PhaseKey)
	}
	if p.FilesDone == nil || *p.FilesDone != 4866 {
		t.Fatalf("files_done=%v", p.FilesDone)
	}
	if p.Percent == nil || *p.Percent < 73.9 || *p.Percent > 74.1 {
		t.Fatalf("percent=%v", p.Percent)
	}
}

func TestMergeBootstrapProgress_NeverRegressesBetweenPolls(t *testing.T) {
	download := bootstrapProgress{
		PhaseKey:        "downloading",
		Phase:           "Downloading snapshot",
		Percent:         f64(100),
		DownloadedBytes: u64(twentyGiB),
		TotalBytes:      u64(twentyGiB),
		ElapsedSeconds:  i64(38),
		Source:          "mithril_log",
		LogAvailable:    true,
	}
	unpackZero := bootstrapProgress{
		PhaseKey:        "unpacking",
		Phase:           "Unpacking snapshot",
		Percent:         f64(0),
		DownloadedBytes: u64(0),
		TotalBytes:      u64(twentyGiB),
		ElapsedSeconds:  i64(2),
		Source:          "mithril_log",
		LogAvailable:    true,
		RawLogs:         []string{"Restoring snapshot Unpacking archive"},
	}
	merged := mergeBootstrapProgress(download, unpackZero)
	if merged.PhaseKey != "downloading" {
		t.Fatalf("phase bounced to %q", merged.PhaseKey)
	}
	if merged.Percent == nil || *merged.Percent < 99.5 {
		t.Fatalf("percent bounced to %v", merged.Percent)
	}
	if merged.ElapsedSeconds == nil || *merged.ElapsedSeconds != 38 {
		t.Fatalf("elapsed bounced to %v", merged.ElapsedSeconds)
	}
	if merged.DownloadedBytes == nil || *merged.DownloadedBytes == 0 {
		t.Fatalf("downloaded bytes bounced to %v", merged.DownloadedBytes)
	}

	backToDownload := mergeBootstrapProgress(merged, download)
	if backToDownload.PhaseKey != "downloading" || backToDownload.Percent == nil || *backToDownload.Percent < 99.5 {
		t.Fatalf("round-trip poll bounced: %+v", backToDownload)
	}
}

func TestMergeBootstrapProgress_AllowsRealUnpackAdvance(t *testing.T) {
	prev := bootstrapProgress{PhaseKey: "downloading", Phase: "Downloading snapshot", Percent: f64(100), ElapsedSeconds: i64(38), DownloadedBytes: u64(twentyGiB)}
	cur := bootstrapProgress{PhaseKey: "unpacking", Phase: "Unpacking snapshot", Percent: f64(12.5), ElapsedSeconds: i64(70), DownloadedBytes: u64(2 << 30), TotalBytes: u64(twentyGiB)}
	merged := mergeBootstrapProgress(prev, cur)
	if merged.PhaseKey != "unpacking" {
		t.Fatalf("phase_key=%q want unpacking", merged.PhaseKey)
	}
	if merged.Percent == nil || *merged.Percent < 12 || *merged.Percent > 13 {
		t.Fatalf("percent=%v", merged.Percent)
	}
	if merged.ElapsedSeconds == nil || *merged.ElapsedSeconds < 70 {
		t.Fatalf("elapsed=%v", merged.ElapsedSeconds)
	}
}

func TestBootstrapTracker_PollSequenceDoesNotBounce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, bootstrapLogName)
	var tr bootstrapTracker

	write := func(s string) {
		if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("[00:00:38] 100.0% 20.74 GiB / 20.74 GiB downloading snapshot\r")
	p1 := tr.Apply(path, parseBootstrapLog(mustRead(t, path)))
	write("[00:00:38] 100.0% 20.74 GiB / 20.74 GiB downloading snapshot\r" +
		"[00:00:02] 0.0% 0 B / 20.74 GiB Restoring snapshot Unpacking archive\r")
	p2 := tr.Apply(path, parseBootstrapLog(mustRead(t, path)))
	write("[00:00:38] 100.0% 20.74 GiB / 20.74 GiB downloading snapshot\r")
	p3 := tr.Apply(path, parseBootstrapLog(mustRead(t, path)))

	for i, p := range []bootstrapProgress{p1, p2, p3} {
		if p.PhaseKey != "downloading" {
			t.Errorf("poll %d phase_key=%q", i+1, p.PhaseKey)
		}
		if p.Percent == nil || *p.Percent < 99.5 {
			t.Errorf("poll %d percent=%v", i+1, p.Percent)
		}
		if p.ElapsedSeconds == nil || *p.ElapsedSeconds < 38 {
			t.Errorf("poll %d elapsed=%v", i+1, p.ElapsedSeconds)
		}
	}
}

func TestBootstrapTracker_NewInodeResets(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.log")
	b := filepath.Join(dir, "b.log")
	if err := os.WriteFile(a, []byte("[00:00:38] 100.0% 20.74 GiB / 20.74 GiB downloading snapshot\r"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("[00:00:01] 1.0% 0.2 GiB / 20.74 GiB downloading snapshot\r"), 0o644); err != nil {
		t.Fatal(err)
	}
	var tr bootstrapTracker
	p1 := tr.Apply(a, parseBootstrapLog(mustRead(t, a)))
	if p1.Percent == nil || *p1.Percent < 99 {
		t.Fatalf("first run percent=%v", p1.Percent)
	}
	p2 := tr.Apply(b, parseBootstrapLog(mustRead(t, b)))
	if p2.PhaseKey != "downloading" {
		t.Fatalf("new inode phase=%q", p2.PhaseKey)
	}
	if p2.Percent == nil || *p2.Percent > 2 {
		t.Fatalf("new inode should reset percent, got %v", p2.Percent)
	}
}

func TestBootstrapTracker_SmallFilePhaseRewindIsNewRun(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, bootstrapLogName)
	var tr bootstrapTracker
	if err := os.WriteFile(path, []byte("[00:12:10] #####>-----  4000000/8000000   900 slots/s (eta: 1h 14m) importing immutable db\r"), 0o644); err != nil {
		t.Fatal(err)
	}
	p1 := tr.Apply(path, parseBootstrapLog(mustRead(t, path)))
	if p1.PhaseKey != "rebuilding" {
		t.Fatalf("setup phase=%q", p1.PhaseKey)
	}
	if err := os.WriteFile(path, []byte("[00:00:38] 100.0% 20.74 GiB / 20.74 GiB downloading snapshot\r[00:00:02] 0.0% 0 B / 20.74 GiB Unpacking archive\r"), 0o644); err != nil {
		t.Fatal(err)
	}
	p2 := tr.Apply(path, parseBootstrapLog(mustRead(t, path)))
	if p2.PhaseKey != "downloading" {
		t.Fatalf("rewritten small log should reset, phase=%q", p2.PhaseKey)
	}
	if p2.Percent == nil || *p2.Percent < 99.5 {
		t.Fatalf("percent=%v", p2.Percent)
	}
}

func TestPhaseFor_RestoringSnapshotIsUnpacking(t *testing.T) {
	key, label, ok := phaseFor("Restoring snapshot Unpacking archive")
	if !ok || key != "unpacking" {
		t.Fatalf("got %q %q ok=%v", key, label, ok)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
