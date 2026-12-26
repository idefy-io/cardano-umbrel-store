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

func TestHandshakeCompletedInitiatorIsOutbound(t *testing.T) {
	tail := newLogTailer("")
	tail.ingestLine(`{"timestamp":"2026-12-26T00:00:00Z","level":"INFO","fields":{"message":"manager.peer.handshake_completed","peer":"138.201.10.22:3001","conn_id":11,"role":"initiator","full_duplex":true,"advertisable":true,"n2n_version":14,"initiator_only_diffusion_mode":false,"peer_sharing":"Enabled"},"target":"amaru::protocols::manager::peer"}`)
	roles := tail.handshakeRoles()
	if len(roles) != 1 || roles[0].IP != "138.201.10.22" || roles[0].Port != 3001 || roles[0].Direction != "out" || roles[0].ConnID != "11" {
		t.Fatalf("initiator handshake: %+v", roles)
	}
	ps := tail.peers()
	if len(ps) != 1 || ps[0].Direction != "out" || ps[0].Kind != "handshake" {
		t.Fatalf("live peer from handshake: %+v", ps)
	}
}

func TestHandshakeCompletedResponderIsInbound(t *testing.T) {
	tail := newLogTailer("")
	tail.ingestLine(`{"timestamp":"2026-12-26T00:00:00Z","level":"INFO","fields":{"message":"manager.peer.handshake_completed","peer":"65.21.99.4:51200","conn_id":22,"role":"responder","full_duplex":true,"advertisable":false,"n2n_version":14,"initiator_only_diffusion_mode":false,"peer_sharing":"Disabled"},"target":"amaru::protocols::manager::peer"}`)
	roles := tail.handshakeRoles()
	if len(roles) != 1 || roles[0].Direction != "in" || roles[0].ConnID != "22" {
		t.Fatalf("responder handshake: %+v", roles)
	}
}

func TestHandshakeClearedOnDisconnectByConnID(t *testing.T) {
	tail := newLogTailer("")
	tail.ingestLine(`{"level":"INFO","fields":{"message":"manager.peer.handshake_completed","peer":"138.201.10.22:3001","conn_id":11,"role":"initiator"},"target":"amaru::protocols"}`)
	if len(tail.handshakeRoles()) != 1 {
		t.Fatal("expected handshake role")
	}
	tail.ingestLine(`{"level":"INFO","fields":{"message":"manager.peer.disconnecting","peer":"138.201.10.22:3001","conn_id":11,"direction":"outbound"},"target":"amaru::protocols"}`)
	if len(tail.handshakeRoles()) != 0 {
		t.Fatalf("disconnect by conn_id should clear handshake: %+v", tail.handshakeRoles())
	}
	if len(tail.peers()) != 0 {
		t.Fatalf("disconnect should clear live peer: %+v", tail.peers())
	}
}

func TestHandshakeClearedOnDisconnectByPeer(t *testing.T) {
	tail := newLogTailer("")
	tail.ingestLine(`{"level":"INFO","fields":{"message":"manager.peer.handshake_completed","peer":"54.81.20.11:3001","conn_id":7,"role":"initiator"},"target":"amaru::protocols"}`)
	tail.ingestLine(`{"level":"INFO","fields":{"message":"manager.peer.connection_died_handled","peer":"54.81.20.11:3001","outcome":"peer_removed"},"target":"amaru::protocols"}`)
	if len(tail.handshakeRoles()) != 0 {
		t.Fatalf("disconnect by peer should clear handshake: %+v", tail.handshakeRoles())
	}
}

func TestHandshakeIgnoresNonInfoLevel(t *testing.T) {
	tail := newLogTailer("")
	tail.ingestLine(`{"level":"DEBUG","fields":{"message":"manager.peer.handshake_completed","peer":"138.201.10.22:3001","conn_id":1,"role":"initiator"},"target":"amaru::protocols"}`)
	if len(tail.handshakeRoles()) != 0 {
		t.Fatalf("DEBUG handshake must be ignored: %+v", tail.handshakeRoles())
	}
}

func TestIngestPeerEventStoresNormalizedDirection(t *testing.T) {
	tail := newLogTailer("")
	tail.ingestLine(`{"level":"INFO","fields":{"message":"manager.peer.connect","peer":"138.201.10.22:3001"},"target":"amaru::protocols"}`)
	ps := tail.peers()
	if len(ps) != 1 || ps[0].Direction != "out" {
		t.Fatalf("connect fallback should store out: %+v", ps)
	}
}

func TestRecentAdoptedBlocksFromTip(t *testing.T) {
	tail := newLogTailer("")
	tail.ingestLine(`{"timestamp":"2026-12-26T12:00:00Z","level":"INFO","fields":{"message":"tip.adopt","slot":100,"block_height":10,"epoch":1},"target":"amaru::node"}`)
	tail.ingestLine(`{"timestamp":"2026-12-26T12:00:20Z","level":"INFO","fields":{"message":"tip.adopt","slot":120,"block_height":11,"epoch":1},"target":"amaru::node"}`)
	tail.ingestLine(`{"timestamp":"2026-12-26T12:00:40Z","level":"INFO","fields":{"message":"tip.adopt","slot":140,"block_height":12,"epoch":1},"target":"amaru::node"}`)
	blocks := tail.blocks()
	if len(blocks) != 3 {
		t.Fatalf("want 3 blocks, got %d: %+v", len(blocks), blocks)
	}
	if blocks[0].Height == nil || *blocks[0].Height != 12 {
		t.Fatalf("newest first: %+v", blocks[0])
	}
	if blocks[2].Height == nil || *blocks[2].Height != 10 {
		t.Fatalf("oldest last: %+v", blocks[2])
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
