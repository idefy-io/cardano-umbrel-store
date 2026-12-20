package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractTimestampMsRealMidnightExtrinsic(t *testing.T) {
	// Live Midnight Preview Timestamp::set extrinsic captured 20 Dec 2026:
	// 0x28 (len=10) 05 (bare v5) 01 (pallet Timestamp) 00 (call set) 0b a01e8293a201 (compact u64 LE)
	ts, ok := extractTimestampMs([]string{"0x280501000ba01e8293a201"})
	if !ok {
		t.Fatalf("expected timestamp to decode")
	}
	want := int64(0x01a293821ea0)
	if ts != want {
		t.Fatalf("timestamp mismatch: got %d, want %d", ts, want)
	}
}

func TestExtractAuraSlotRealDigest(t *testing.T) {
	// Live Midnight Preview Aura PreRuntime digest log:
	slot, ok := extractAuraSlot([]string{
		"0x066175726120e2f7db1100000000",
		"0x044d4e535610cc881e00",
	})
	if !ok {
		t.Fatalf("expected Aura slot to decode")
	}
	want := uint64(0x11dbf7e2) // 299628514
	if slot != want {
		t.Fatalf("slot mismatch: got %d, want %d", slot, want)
	}
}

func TestRingBufferOrderingAndFinalityFrontier(t *testing.T) {
	store := NewSettingsStore("")
	tr := NewTracker(store)

	// Insert 30 blocks out of order with 6s spacing.
	baseTS := int64(1797771000000)
	for n := uint64(100); n < 130; n++ {
		tr.recordBlock(BlockRecord{
			Number:         n,
			Hash:           "0xhash",
			TimestampMs:    baseTS + int64(n-100)*6000,
			ExtrinsicCount: 3,
		}, 42)
	}

	blocks := tr.SnapshotBlocks()
	if blocks.Count != MaxRingBlocks {
		t.Fatalf("expected ring capped at %d, got %d", MaxRingBlocks, blocks.Count)
	}
	if blocks.Blocks[0].Number != 129 || blocks.Blocks[MaxRingBlocks-1].Number != 106 {
		t.Fatalf("unexpected ring bounds: newest=%d oldest=%d", blocks.Blocks[0].Number, blocks.Blocks[MaxRingBlocks-1].Number)
	}
	for _, b := range blocks.Blocks {
		if b.FinalityState != "best" {
			t.Fatalf("expected block %d to be best before finality update, got %s", b.Number, b.FinalityState)
		}
	}

	// Advance finality frontier to 127 (2 blocks behind best 129).
	tr.recordFinalized(127, "0xfin127")
	st := tr.SnapshotStatus()
	if st.FinalityLagBlocks != 2 {
		t.Fatalf("expected FinalityLagBlocks=2, got %d", st.FinalityLagBlocks)
	}
	if st.FinalityLagSec != 12.0 {
		t.Fatalf("expected FinalityLagSec=12.0, got %.1f", st.FinalityLagSec)
	}
	if st.AvgBlockTimeSec != 6.0 {
		t.Fatalf("expected AvgBlockTimeSec=6.0, got %.1f", st.AvgBlockTimeSec)
	}

	blocks = tr.SnapshotBlocks()
	for _, b := range blocks.Blocks {
		if b.Number > 127 && b.FinalityState != "best" {
			t.Fatalf("block %d should remain best, got %s", b.Number, b.FinalityState)
		}
		if b.Number <= 127 && b.FinalityState != "finalized" {
			t.Fatalf("block %d should be finalized, got %s", b.Number, b.FinalityState)
		}
	}
}

func TestParseCommitteeSnapshot(t *testing.T) {
	var sc SidechainStatus
	sc.Sidechain.Epoch = 998761
	sc.Mainchain.Epoch = 1517

	dParam := DParameter{NumPermissionedCandidates: 6, NumRegisteredCandidates: 2}
	ariadne := AriadneParametersResponse{
		DParameter: dParam,
		PermissionedCandidates: []AriadnePermissionedCandidate{
			{SidechainPublicKey: "0xaaa", Keys: map[string]string{"aura": "0x1", "gran": "0x2", "beef": "0x3"}, IsValid: true},
		},
	}
	epochComm := EpochCommitteeResponse{
		SidechainEpoch: 998761,
		Committee: []struct {
			SidechainPubKey string `json:"sidechainPubKey"`
		}{
			{SidechainPubKey: "0xAAA"},
			{SidechainPubKey: "0xBBB"},
		},
	}

	snap := parseCommitteeSnapshot(sc, dParam, true, ariadne, true, epochComm, true, []string{"sidechain_getStatus"})
	if !snap.Available || snap.FederatedSeats != 6 || snap.RegisteredSeats != 2 || snap.TotalSeats != 8 {
		t.Fatalf("unexpected seat counts: %+v", snap)
	}
	if len(snap.Members) != 2 {
		t.Fatalf("expected 2 members, got %d", len(snap.Members))
	}
	if snap.Members[0].SeatType != "federated" || snap.Members[1].SeatType != "registered" {
		t.Fatalf("unexpected seat types: %+v", snap.Members)
	}
}

func TestSettingsStorePermissionsAndMasking(t *testing.T) {
	tmp := t.TempDir()
	store := NewSettingsStore(tmp)

	rawToken := "midnightmainnet_supersecret_9876"
	pub, err := store.Update(UpdateSettingsRequest{
		Network:         NetworkMainnet,
		BlockfrostToken: &rawToken,
	})
	if err != nil {
		t.Fatalf("update settings: %v", err)
	}
	if !pub.TokenSet {
		t.Fatalf("expected TokenSet=true")
	}
	if strings.Contains(pub.TokenMasked, "supersecret") {
		t.Fatalf("raw secret leaked in masked token: %s", pub.TokenMasked)
	}
	if !strings.HasSuffix(pub.TokenMasked, "9876") {
		t.Fatalf("expected masked token suffix 9876, got %s", pub.TokenMasked)
	}

	fi, err := os.Stat(filepath.Join(tmp, "settings.json"))
	if err != nil {
		t.Fatalf("stat settings.json: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0600 {
		t.Fatalf("expected settings.json perm 0600, got %04o", perm)
	}

	// Reload from disk and verify persistence + clearToken.
	store2 := NewSettingsStore(tmp)
	if store2.GetStored().BlockfrostToken != rawToken {
		t.Fatalf("reloaded token mismatch")
	}
	pub2, err := store2.Update(UpdateSettingsRequest{
		Network:    NetworkPreview,
		ClearToken: true,
	})
	if err != nil {
		t.Fatalf("clear token: %v", err)
	}
	if pub2.TokenSet || pub2.TokenMasked != "" {
		t.Fatalf("expected cleared token, got %+v", pub2)
	}
}
