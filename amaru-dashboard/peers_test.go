package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLookupGeoIPHetznerAndAWS(t *testing.T) {
	h := lookupGeoIP("138.201.10.22")
	if !h.Mapped || h.Code != "FRA" {
		t.Fatalf("Hetzner FRA: %+v", h)
	}
	a := lookupGeoIP("54.81.20.11")
	if !a.Mapped || a.Code != "IAD" {
		t.Fatalf("AWS IAD: %+v", a)
	}
}

func TestLookupGeoIPPrivateUnmapped(t *testing.T) {
	g := lookupGeoIP("192.168.1.50")
	if g.Mapped || g.Code != "LAN" {
		t.Fatalf("private should be LAN unmapped: %+v", g)
	}
	g6 := lookupGeoIP("2001:db8::1")
	if g6.Mapped || g6.Code != "IP6" {
		t.Fatalf("IPv6 unmapped: %+v", g6)
	}
}

func TestSkipPeerIPFiltersLoopbackAndPrivate(t *testing.T) {
	if !skipPeerIP("127.0.0.1") || !skipPeerIP("10.0.0.4") || !skipPeerIP("172.18.0.2") {
		t.Fatal("expected loopback/private skip")
	}
	if skipPeerIP("138.201.10.22") {
		t.Fatal("public Hetzner IP should not be skipped")
	}
}

func TestParsePeerEndpoint(t *testing.T) {
	ip, port, ok := parsePeerEndpoint("138.201.10.22:3001")
	if !ok || ip != "138.201.10.22" || port != 3001 {
		t.Fatalf("v4: %s %d %v", ip, port, ok)
	}
	ip, port, ok = parsePeerEndpoint("[2a0a:8dc0:705f::a]:47108")
	if !ok || ip != "2a0a:8dc0:705f::a" || port != 47108 {
		t.Fatalf("v6: %s %d %v", ip, port, ok)
	}
	if _, _, ok := parsePeerEndpoint("127.0.0.1:3001"); ok {
		t.Fatal("loopback must be rejected")
	}
	if _, _, ok := parsePeerEndpoint("relay.example.com:3001"); ok {
		t.Fatal("hostname must be rejected")
	}
}

func TestLoadPeerSnapshotGeoIPAndDirs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "peers-snapshot.json")
	body := `{
	  "collectedAt": "2026-12-26T00:00:00Z",
	  "source": "proc_net_tcp",
	  "peers": [
	    {"ip": "138.201.10.22", "port": 3001, "localPort": 45001, "direction": "out", "rttMs": null, "state": "established"},
	    {"ip": "54.81.20.11", "port": 3001, "localPort": 45002, "direction": "out", "rttMs": 28.0, "state": "established"},
	    {"ip": "65.21.99.4", "port": 51200, "localPort": 3001, "direction": "in", "state": "established"},
	    {"ip": "127.0.0.1", "port": 3001, "localPort": 45003, "direction": "out"},
	    {"ip": "172.18.0.6", "port": 44112, "localPort": 3001, "direction": "in"}
	  ]
	}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	b := loadPeerSnapshot(path, 3001)
	if b.Source != "proc_net_tcp" {
		t.Fatalf("source %q", b.Source)
	}
	if len(b.List) != 3 {
		t.Fatalf("expected 3 public peers, got %d: %+v", len(b.List), b.List)
	}
	if b.Out != 2 || b.In != 1 {
		t.Fatalf("dirs out=%d in=%d", b.Out, b.In)
	}
	if b.Median == nil || *b.Median != 28.0 {
		t.Fatalf("median %+v (RTT omitted peers must not invent a number; only the one ss RTT counts)", b.Median)
	}
	var sawFRA, sawIAD, sawHEL bool
	for _, p := range b.List {
		if p.ID == "" || p.Label == "" {
			t.Fatalf("missing id/label: %+v", p)
		}
		switch p.Code {
		case "FRA":
			sawFRA = true
			if !p.Mapped || p.Lat == nil {
				t.Fatalf("FRA should be mapped: %+v", p)
			}
		case "IAD":
			sawIAD = true
		case "HEL":
			sawHEL = true
		}
		if p.IP == "54.81.20.11" && (p.RttMs == nil || *p.RttMs != 28.0) {
			t.Fatalf("kept real RTT: %+v", p)
		}
		if p.IP == "138.201.10.22" && p.RttMs != nil {
			t.Fatalf("must not invent RTT: %+v", p)
		}
	}
	if !sawFRA || !sawIAD || !sawHEL {
		t.Fatalf("geo codes missing: %+v", b.List)
	}
}

func TestMergePrefersFreshEmptySnapshotOverLogs(t *testing.T) {
	age := int64(3)
	snap := peerBundle{List: []peerEntry{}, Source: "proc_net_tcp", AgeSec: &age}
	logs := []peerEntry{{IP: "138.201.10.22", Port: 3001, Direction: "out"}}
	got := mergePeerBundles(snap, logs)
	if len(got.List) != 0 || got.Source != "proc_net_tcp" {
		t.Fatalf("fresh empty snapshot must win: %+v", got)
	}
}

func TestMergeFallsBackToLogPeers(t *testing.T) {
	got := mergePeerBundles(peerBundle{}, []peerEntry{{IP: "138.201.10.22", Port: 3001, Direction: "out", Code: "FRA"}})
	if got.Source != "amaru.ndjson" || len(got.List) != 1 {
		t.Fatalf("log fallback: %+v", got)
	}
}

func TestMergeStaleSnapshotFallsBackToLogs(t *testing.T) {
	age := int64(120)
	snap := peerBundle{
		List:   []peerEntry{{IP: "1.2.3.4", Port: 3001, Direction: "out"}},
		Source: "proc_net_tcp",
		AgeSec: &age,
	}
	logs := []peerEntry{{IP: "138.201.10.22", Port: 3001, Direction: "out", Code: "FRA"}}
	got := mergePeerBundles(snap, logs)
	if got.Source != "amaru.ndjson" || len(got.List) != 1 || got.List[0].IP != "138.201.10.22" {
		t.Fatalf("stale snapshot must yield to live log connects: %+v", got)
	}
}

func TestMergeStaleSnapshotKeptWhenNoLogs(t *testing.T) {
	age := int64(120)
	snap := peerBundle{
		List:   []peerEntry{{IP: "54.81.20.11", Port: 3001, Direction: "out"}},
		Source: "proc_net_tcp",
		AgeSec: &age,
	}
	got := mergePeerBundles(snap, nil)
	if got.Source != "proc_net_tcp" || len(got.List) != 1 {
		t.Fatalf("stale snapshot is better than an empty globe: %+v", got)
	}
}
