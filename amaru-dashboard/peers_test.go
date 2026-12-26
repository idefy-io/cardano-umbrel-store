package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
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

func TestNormalizeDirDoesNotGuessInboundFromListenPort(t *testing.T) {
	if got := normalizeDir("", 3001, 3001); got != "" {
		t.Fatalf("empty dir + localPort 3001 must not become inbound, got %q", got)
	}
	if got := normalizeDir("in", 3001, 3001); got != "in" {
		t.Fatalf("explicit in kept: %q", got)
	}
	if got := normalizeDir("out", 3001, 3001); got != "out" {
		t.Fatalf("explicit out kept even on listen port: %q", got)
	}
	if got := normalizeDir("", 45001, 3001); got != "" {
		t.Fatalf("empty dir on ephemeral port stays empty, got %q", got)
	}
}

func TestLoadPeerSnapshotEmptyDirectionStaysEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "peers-snapshot.json")
	body := `{
	  "collectedAt": "` + time.Now().UTC().Format(time.RFC3339) + `",
	  "source": "ss",
	  "peers": [
	    {"ip": "138.201.10.22", "port": 3001, "localPort": 3001, "direction": "", "state": "established"}
	  ]
	}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	b := loadPeerSnapshot(path, 3001)
	if len(b.List) != 1 {
		t.Fatalf("list: %+v", b.List)
	}
	if b.List[0].Direction != "" {
		t.Fatalf("must not infer in from localPort 3001, got %q", b.List[0].Direction)
	}
	if b.Out != 0 || b.In != 0 {
		t.Fatalf("unknown must not count as in or out: out=%d in=%d", b.Out, b.In)
	}
}

func TestSnapshotListenPortPlusHandshakeInitiatorIsOutbound(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "peers-snapshot.json")
	body := `{
	  "collectedAt": "` + time.Now().UTC().Format(time.RFC3339) + `",
	  "source": "ss",
	  "peers": [
	    {"ip": "138.201.10.22", "port": 3001, "localPort": 3001, "direction": "in", "rttMs": 12.5, "state": "established"}
	  ]
	}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	snap := loadPeerSnapshot(path, 3001)
	if len(snap.List) != 1 {
		t.Fatalf("snap: %+v", snap)
	}
	tail := newLogTailer("")
	tail.ingestLine(`{"timestamp":"2026-12-26T00:00:00Z","level":"INFO","fields":{"message":"manager.peer.handshake_completed","peer":"138.201.10.22:3001","conn_id":9,"role":"initiator"},"target":"amaru::protocols::manager::peer"}`)
	got := mergePeerBundlesWithRoles(snap, enrichLogPeers(tail.peers()), enrichLogPeers(tail.handshakeRoles()))
	if got.List[0].Direction != "out" {
		t.Fatalf("localPort 3001 + snapshot in + initiator => out, got %+v", got.List[0])
	}
	if got.Out != 1 || got.In != 0 {
		t.Fatalf("counts out=%d in=%d", got.Out, got.In)
	}
	if got.Median == nil || *got.Median != 12.5 {
		t.Fatalf("snapshot RTT must be kept: %+v", got.Median)
	}
}

func TestSnapshotListenPortPlusHandshakeResponderIsInbound(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "peers-snapshot.json")
	body := `{
	  "collectedAt": "` + time.Now().UTC().Format(time.RFC3339) + `",
	  "source": "ss",
	  "peers": [
	    {"ip": "65.21.99.4", "port": 51200, "localPort": 3001, "direction": "", "state": "established"}
	  ]
	}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	snap := loadPeerSnapshot(path, 3001)
	tail := newLogTailer("")
	tail.ingestLine(`{"timestamp":"2026-12-26T00:00:00Z","level":"INFO","fields":{"message":"manager.peer.handshake_completed","peer":"65.21.99.4:51200","conn_id":8,"role":"responder"},"target":"amaru::protocols::manager::peer"}`)
	got := mergePeerBundlesWithRoles(snap, nil, enrichLogPeers(tail.handshakeRoles()))
	if len(got.List) != 1 || got.List[0].Direction != "in" {
		t.Fatalf("localPort 3001 + empty dir + responder => in, got %+v", got)
	}
	if got.Out != 0 || got.In != 1 {
		t.Fatalf("counts out=%d in=%d", got.Out, got.In)
	}
}

func TestMergeHandshakeInitiatorOverridesListenPortInbound(t *testing.T) {
	age := int64(2)
	snap := peerBundle{
		List: []peerEntry{{
			IP:        "138.201.10.22",
			Port:      3001,
			Direction: "in",
			State:     "established",
		}},
		Source: "ss",
		AgeSec: &age,
		Out:    0,
		In:     1,
	}
	roles := []peerEntry{{
		IP:        "138.201.10.22",
		Port:      3001,
		Direction: "out",
		Source:    "handshake",
	}}
	got := mergePeerBundlesWithRoles(snap, nil, roles)
	if len(got.List) != 1 {
		t.Fatalf("list: %+v", got)
	}
	if got.List[0].Direction != "out" {
		t.Fatalf("initiator handshake must win over snapshot in/localPort 3001, got %q", got.List[0].Direction)
	}
	if got.Out != 1 || got.In != 0 {
		t.Fatalf("counts out=%d in=%d", got.Out, got.In)
	}
}

func TestMergeHandshakeResponderOnListenPort(t *testing.T) {
	age := int64(2)
	snap := peerBundle{
		List: []peerEntry{{
			IP:        "65.21.99.4",
			Port:      51200,
			Direction: "",
		}},
		Source: "ss",
		AgeSec: &age,
	}
	roles := []peerEntry{{
		IP:        "65.21.99.4",
		Port:      51200,
		Direction: "in",
		Source:    "handshake",
	}}
	got := mergePeerBundlesWithRoles(snap, nil, roles)
	if got.List[0].Direction != "in" {
		t.Fatalf("responder must be inbound, got %q", got.List[0].Direction)
	}
	if got.Out != 0 || got.In != 1 {
		t.Fatalf("counts out=%d in=%d", got.Out, got.In)
	}
}

func TestMergeFreshSnapshotUnknownWithoutHandshake(t *testing.T) {
	age := int64(1)
	snap := peerBundle{
		List: []peerEntry{{
			IP:        "54.81.20.11",
			Port:      3001,
			Direction: "in",
		}},
		Source: "ss",
		AgeSec: &age,
		In:     1,
	}
	got := mergePeerBundlesWithRoles(snap, nil, nil)
	if got.List[0].Direction != "unknown" {
		t.Fatalf("no handshake => unknown, never keep guessed in: %q", got.List[0].Direction)
	}
	if got.Out != 0 || got.In != 0 {
		t.Fatalf("unknown must not count as inbound: out=%d in=%d", got.Out, got.In)
	}
}

func TestMergeFreshSnapshotKeepsKernelList(t *testing.T) {
	age := int64(4)
	snap := peerBundle{
		List: []peerEntry{
			{IP: "138.201.10.22", Port: 3001, Direction: ""},
			{IP: "65.21.99.4", Port: 51200, Direction: "in"},
		},
		Source: "ss",
		AgeSec: &age,
		Median: ptrFloat(28),
	}
	logs := []peerEntry{{IP: "1.2.3.4", Port: 3001, Direction: "out"}}
	roles := []peerEntry{
		{IP: "138.201.10.22", Port: 3001, Direction: "out"},
		{IP: "65.21.99.4", Port: 51200, Direction: "in"},
	}
	got := mergePeerBundlesWithRoles(snap, logs, roles)
	if got.Source != "ss" || len(got.List) != 2 {
		t.Fatalf("fresh snapshot list must stay authoritative: %+v", got)
	}
	dirs := map[string]string{}
	for _, p := range got.List {
		dirs[p.IP] = p.Direction
	}
	if dirs["138.201.10.22"] != "out" || dirs["65.21.99.4"] != "in" {
		t.Fatalf("joined dirs: %+v", dirs)
	}
	if got.Out != 1 || got.In != 1 {
		t.Fatalf("counts out=%d in=%d", got.Out, got.In)
	}
}

func TestCountDirsIgnoresUnknown(t *testing.T) {
	out, in := countDirs([]peerEntry{
		{Direction: "out"},
		{Direction: "out"},
		{Direction: "in"},
		{Direction: "unknown"},
		{Direction: ""},
	})
	if out != 2 || in != 1 {
		t.Fatalf("out=%d in=%d", out, in)
	}
}

func TestEnrichLogPeersStoresNormalizedDirection(t *testing.T) {
	list := enrichLogPeers([]observedPeer{
		{IP: "138.201.10.22", Port: 3001, Direction: "initiator", Kind: "handshake"},
		{IP: "65.21.99.4", Port: 51200, Direction: "responder", Kind: "handshake"},
		{IP: "54.81.20.11", Port: 3001, Direction: "", Kind: "connect"},
	})
	got := map[string]string{}
	for _, p := range list {
		got[p.IP] = p.Direction
	}
	if got["138.201.10.22"] != "out" {
		t.Fatalf("initiator stored as out, got %+v", got)
	}
	if got["65.21.99.4"] != "in" {
		t.Fatalf("responder stored as in, got %+v", got)
	}
	if got["54.81.20.11"] != "" {
		t.Fatalf("empty dir must be stored empty, not guessed out: %+v", got)
	}
}

func ptrFloat(v float64) *float64 { return &v }
