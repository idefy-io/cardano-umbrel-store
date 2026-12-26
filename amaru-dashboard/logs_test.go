package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIngestJSONTipAdopt(t *testing.T) {
	tail := newLogTailer("")
	line := `{"timestamp":"2026-12-24T14:29:22.123456Z","level":"INFO","fields":{"message":"tip.adopt","slot":141850432,"block_height":12840122,"adopt_kind":"roll_forward","epoch":651},"target":"amaru::node"}`
	tail.ingestLine(line)
	tip := tail.tip()
	if tip.Unavailable {
		t.Fatalf("expected a tip, got unavailable: %+v", tip)
	}
	if tip.Slot == nil || *tip.Slot != 141850432 {
		t.Fatalf("slot: %+v", tip.Slot)
	}
	if tip.Height == nil || *tip.Height != 12840122 {
		t.Fatalf("height: %+v", tip.Height)
	}
	if tip.Epoch == nil || *tip.Epoch != 651 {
		t.Fatalf("epoch: %+v", tip.Epoch)
	}
	if tip.AdoptKind != "roll_forward" {
		t.Fatalf("adopt_kind: %q", tip.AdoptKind)
	}
	if tip.Source != "amaru.ndjson" {
		t.Fatalf("source: %q", tip.Source)
	}
}

func TestIngestDoesNotInventTip(t *testing.T) {
	tail := newLogTailer("")
	tail.ingestLine(`{"timestamp":"2026-12-24T14:29:22Z","level":"INFO","fields":{"message":"node.run"},"target":"amaru::cli"}`)
	tip := tail.tip()
	if !tip.Unavailable {
		t.Fatalf("should be unavailable without slot/height, got %+v", tip)
	}
}

func TestIngestPeerCounts(t *testing.T) {
	tail := newLogTailer("")
	tail.ingestLine(`{"fields":{"message":"peers","inbound":4,"outbound":12},"target":"amaru::network"}`)
	if tail.inbound() == nil || *tail.inbound() != 4 {
		t.Fatalf("inbound %+v", tail.inbound())
	}
	if tail.outbound() == nil || *tail.outbound() != 12 {
		t.Fatalf("outbound %+v", tail.outbound())
	}
}

func TestIngestLivePeerConnectAndDisconnect(t *testing.T) {
	tail := newLogTailer("")
	tail.ingestLine(`{"timestamp":"2026-12-26T00:00:00Z","level":"INFO","fields":{"message":"manager.peer.connect","peer":"138.201.10.22:3001"},"target":"amaru::protocols"}`)
	ps := tail.peers()
	if len(ps) != 1 || ps[0].IP != "138.201.10.22" || ps[0].Port != 3001 || ps[0].Direction != "out" {
		t.Fatalf("connect: %+v", ps)
	}
	tail.ingestLine(`{"fields":{"message":"manager.peer.connect_failed","peer":"138.201.10.22:3001"},"target":"amaru::protocols"}`)
	if len(tail.peers()) != 0 {
		t.Fatalf("failed connect should drop the live peer, got %+v", tail.peers())
	}
}

func TestIngestIgnoresPeerSharingGossip(t *testing.T) {
	tail := newLogTailer("")
	tail.ingestLine(`{"fields":{"message":"peer_selection.sharing.received","peer":"185.182.53.112:7002","peers":"136.243.34.178:8001, 127.0.0.1:7002"},"target":"amaru::protocols"}`)
	if len(tail.peers()) != 0 {
		t.Fatalf("gossip must not become live peers: %+v", tail.peers())
	}
}

func TestIngestSkipsPrivatePeer(t *testing.T) {
	tail := newLogTailer("")
	tail.ingestLine(`{"fields":{"message":"manager.peer.connect","peer":"192.168.90.173:9045"},"target":"amaru::protocols"}`)
	if len(tail.peers()) != 0 {
		t.Fatalf("private connect is not a public live peer: %+v", tail.peers())
	}
}

func TestBootstrapPercentFromLog(t *testing.T) {
	dir := t.TempDir()
	body := "Downloading snapshots\n  12.5%  100MiB / 800MiB\nImporting epoch 650\n"
	if err := os.WriteFile(filepath.Join(dir, ".idefy-bootstrap.log"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	info := readBootstrap(dir, false, "bootstrapping")
	if !info.InProgress {
		t.Fatalf("expected in progress: %+v", info)
	}
	if info.Percent == nil || *info.Percent != 12.5 {
		t.Fatalf("percent %+v", info.Percent)
	}
	if info.Phase != "downloading" && info.Phase != "importing" && info.Phase != "bootstrapping" {
		t.Fatalf("phase %q", info.Phase)
	}
}

func TestBootstrapCompleteSkipsReparseAsInProgress(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, ".idefy-bootstrap.log"), []byte("bootstrap completed at epoch 650\n"), 0o644)
	info := readBootstrap(dir, true, "running")
	if !info.Complete || info.InProgress {
		t.Fatalf("expected complete, not in progress: %+v", info)
	}
}

func TestNetworkBadgeIsUnmistakable(t *testing.T) {
	main := badgeFor("mainnet")
	if main.Kind != "mainnet" || main.Label != "MAINNET" {
		t.Fatalf("mainnet badge: %+v", main)
	}
	pre := badgeFor("preprod")
	if pre.Kind != "testnet" {
		t.Fatalf("preprod kind: %+v", pre)
	}
	if pre.Label != "PREPROD (Testnet — Not Mainnet)" {
		t.Fatalf("preprod label: %q", pre.Label)
	}
}
