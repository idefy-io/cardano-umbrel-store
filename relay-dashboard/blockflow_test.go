package main

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCuratedRegistryPolicyIDs(t *testing.T) {
	expected := map[string]string{
		"c48cbb3d5e57ed56e276bc45f99ab39abe94e6cd7ac39fb402da47ad": "USDM",
		"8db269c3ec630e06ae29f74bc39edd1f87c819f1056206e879a1cd61": "DJED",
		"f66d78b4a3cb3d37afa0ec36461e51ecbde00f26c8f0a68f94b69880": "iUSD",
		"fe7c786ab321f41c654ef6c1af7b3250a613c24e4213e0425a7ae456": "USDA",
		"29d222ce763455e3d7a09a665ce554f00ac89d2e99a1a83d267170c6": "MIN",
		"9a9693a9a37912a5097918f97918d15240c92ab729a0b7c4aa144d77": "SUNDAE",
		"c0ee29a85b13209423b10447d3c2e6a50641a15c57770e27cb9d5073": "WRT",
		"ececc92aeaaac1f5b665f567b01baec8bc2771804b4c21716a87a4e3": "SPLASH",
		"da8c30857834c6ae7203935b89278c532b3995245295456f993e1d24": "LQ",
		"533bb94a8850ee3ccbe483106489399112b74c905342cb1792a797a0": "INDY",
	}

	for policy, entry := range curatedPolicies {
		if len(policy) != 56 {
			t.Errorf("policy %q (%s) has length %d, want 56 hex chars", policy, entry.Symbol, len(policy))
		}
		if _, err := hex.DecodeString(policy); err != nil {
			t.Errorf("policy %q (%s) is not valid hex: %v", policy, entry.Symbol, err)
		}
	}

	for policy, wantSym := range expected {
		e, ok := lookupPolicy(policy)
		if !ok {
			t.Errorf("missing expected policy %s (%s)", policy, wantSym)
			continue
		}
		if e.Symbol != wantSym {
			t.Errorf("policy %s symbol = %q, want %q", policy, e.Symbol, wantSym)
		}
	}
}

func TestClassifyAllFiveCategories(t *testing.T) {
	// 1. DeFi / DEX: Minswap + USDM should classify as defi_dex (not stablecoin).
	defi := classifyTxFacts(txFacts{
		Hash:            strings.Repeat("a", 64),
		Lovelace:        14_200_000_000,
		FeeLovelace:     410_000,
		OutputCount:     3,
		HasPlutusScript: true,
		PlutusVersion:   "V3",
		HasRedeemers:    true,
		Assets: []txAssetFact{
			{PolicyHex: "29d222ce763455e3d7a09a665ce554f00ac89d2e99a1a83d267170c6", RawName: []byte("MIN"), Quantity: 500_000_000},
			{PolicyHex: "c48cbb3d5e57ed56e276bc45f99ab39abe94e6cd7ac39fb402da47ad", RawName: []byte("USDM"), Quantity: 8_940_000_000},
		},
	})
	if defi.Category != CatDeFiDEX {
		t.Fatalf("defi category = %q, want %q", defi.Category, CatDeFiDEX)
	}
	if !strings.Contains(defi.Summary, "Minswap") || !strings.Contains(defi.Summary, "USDM") {
		t.Errorf("unexpected defi summary: %q", defi.Summary)
	}

	// 2. Stablecoin without DEX/Plutus script.
	stab := classifyTxFacts(txFacts{
		Hash:        strings.Repeat("b", 64),
		Lovelace:    2_400_000,
		FeeLovelace: 195_000,
		OutputCount: 2,
		Assets: []txAssetFact{
			{PolicyHex: "8db269c3ec630e06ae29f74bc39edd1f87c819f1056206e879a1cd61", RawName: []byte("DjedMicroUSD"), Quantity: 12_500_000_000},
		},
	})
	if stab.Category != CatStablecoin {
		t.Fatalf("stablecoin category = %q, want %q", stab.Category, CatStablecoin)
	}
	if !strings.Contains(stab.Summary, "DJED") {
		t.Errorf("unexpected stablecoin summary: %q", stab.Summary)
	}

	// 3. Staking / Governance.
	gov := classifyTxFacts(txFacts{
		Hash:          strings.Repeat("c", 64),
		Lovelace:      1_500_000,
		FeeLovelace:   190_000,
		OutputCount:   1,
		HasGovernance: true,
	})
	if gov.Category != CatStakingGov {
		t.Fatalf("governance category = %q, want %q", gov.Category, CatStakingGov)
	}
	if !strings.Contains(gov.Summary, "Conway governance") {
		t.Errorf("unexpected governance summary: %q", gov.Summary)
	}

	// 4. NFT / CNFT via CIP-68 prefix + mint.
	cip68Name := append([]byte{0x00, 0x0d, 0xe1, 0x40}, []byte("SpaceBud42")...)
	nft := classifyTxFacts(txFacts{
		Hash:        strings.Repeat("d", 64),
		Lovelace:    3_100_000,
		FeeLovelace: 280_000,
		OutputCount: 2,
		HasCIP68NFT: true,
		Assets: []txAssetFact{
			{PolicyHex: strings.Repeat("1", 56), RawName: cip68Name, Quantity: 1, IsMint: true},
		},
	})
	if nft.Category != CatNFTCNFT {
		t.Fatalf("nft category = %q, want %q", nft.Category, CatNFTCNFT)
	}
	if len(nft.Assets) != 1 || nft.Assets[0].Name != "SpaceBud42" {
		t.Errorf("expected stripped CIP-68 asset name SpaceBud42, got %+v", nft.Assets)
	}

	// 5. Native ADA transfer.
	ada := classifyTxFacts(txFacts{
		Hash:        strings.Repeat("e", 64),
		Lovelace:    245_000_000_000,
		FeeLovelace: 215_000,
		OutputCount: 6,
	})
	if ada.Category != CatNativeADA {
		t.Fatalf("native ada category = %q, want %q", ada.Category, CatNativeADA)
	}
	if !strings.Contains(ada.Summary, "Multi-output transfer") {
		t.Errorf("unexpected native ada summary: %q", ada.Summary)
	}
}

func TestRingBufferAndRateCalculation(t *testing.T) {
	svc := NewBlockFlowService("/ipc/node.socket", defaultMainnetMagic, false)
	baseTime := int64(1766190000)

	// Record 15 blocks spaced 20s apart (3.0 blocks/min).
	for i := 0; i < 15; i++ {
		svc.recordBlock(SealedBlock{
			BlockNumber:      uint64(1000 + i),
			Slot:             uint64(50000 + i*20),
			Hash:             strings.Repeat(string(rune('a'+i)), 64),
			Era:              "Conway",
			SizeBytes:        45000,
			MaxBlockBytes:    cardanoMaxBlockBytes,
			SealedAt:         baseTime + int64(i*20),
			TxCount:          10,
			TotalLovelace:    100_000_000_000,
			CategoryCounts:   map[string]int{CatNativeADA: 6, CatDeFiDEX: 4},
			CategoryLovelace: map[string]uint64{CatNativeADA: 60_000_000_000, CatDeFiDEX: 40_000_000_000},
		})
	}

	snap := svc.Snapshot()
	if snap.Status != "live" {
		t.Fatalf("status = %q, want live", snap.Status)
	}
	if len(snap.RecentBlocks) != blockFlowWindowSize {
		t.Fatalf("recentBlocks len = %d, want %d", len(snap.RecentBlocks), blockFlowWindowSize)
	}
	if snap.RecentBlocks[0].BlockNumber != 1014 {
		t.Errorf("newest block = %d, want 1014", snap.RecentBlocks[0].BlockNumber)
	}
	if snap.RecentBlocks[blockFlowWindowSize-1].BlockNumber != 1003 {
		t.Errorf("oldest block = %d, want 1003", snap.RecentBlocks[blockFlowWindowSize-1].BlockNumber)
	}
	if snap.BlocksPerMin != 3.0 {
		t.Errorf("blocksPerMin = %.1f, want 3.0", snap.BlocksPerMin)
	}
	if snap.AvgIntervalSec != 20.0 {
		t.Errorf("avgIntervalSec = %.1f, want 20.0", snap.AvgIntervalSec)
	}
	if snap.ActivityMix.BlockCount != blockFlowMixWindow {
		t.Errorf("activityMix blockCount = %d, want %d", snap.ActivityMix.BlockCount, blockFlowMixWindow)
	}
	if snap.ActivityMix.TotalTx != 60 {
		t.Errorf("activityMix totalTx = %d, want 60", snap.ActivityMix.TotalTx)
	}

	// Test rollback trims newer blocks.
	svc.handleRollback(uint64(50000 + 12*20))
	snap2 := svc.Snapshot()
	if len(snap2.RecentBlocks) != 10 {
		t.Errorf("after rollback recentBlocks len = %d, want 10", len(snap2.RecentBlocks))
	}
	if snap2.RecentBlocks[0].BlockNumber != 1012 {
		t.Errorf("after rollback newest block = %d, want 1012", snap2.RecentBlocks[0].BlockNumber)
	}
}

func TestAPIBlocksEndpoint(t *testing.T) {
	// 1. Warming mode (default, demoMode=false)
	sWarm := &server{
		cfg:       loadConfig(),
		client:    &http.Client{Timeout: 2 * time.Second},
		blockFlow: NewBlockFlowService("/ipc/node.socket", defaultMainnetMagic, false),
	}
	req := httptest.NewRequest(http.MethodGet, "/api/blocks", nil)
	rec := httptest.NewRecorder()
	sWarm.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("warming /api/blocks status = %d, want 200", rec.Code)
	}
	var warmSnap BlockFlowSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &warmSnap); err != nil {
		t.Fatalf("unmarshal warming snapshot: %v", err)
	}
	if warmSnap.Status != "warming" {
		t.Errorf("warming status = %q, want warming", warmSnap.Status)
	}
	if warmSnap.ExternalAPICalls != 0 {
		t.Errorf("externalApiCalls = %d, want 0", warmSnap.ExternalAPICalls)
	}
	if warmSnap.Protocol != "Ouroboros LocalChainSync" {
		t.Errorf("protocol = %q", warmSnap.Protocol)
	}

	// 2. Demo mode (IDEFY_BLOCKFLOW_DEMO=1)
	sDemo := &server{
		cfg:       loadConfig(),
		client:    &http.Client{Timeout: 2 * time.Second},
		blockFlow: NewBlockFlowService("/ipc/node.socket", defaultMainnetMagic, true),
	}
	rec2 := httptest.NewRecorder()
	sDemo.routes().ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/blocks", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("demo /api/blocks status = %d, want 200", rec2.Code)
	}
	var demoSnap BlockFlowSnapshot
	if err := json.Unmarshal(rec2.Body.Bytes(), &demoSnap); err != nil {
		t.Fatalf("unmarshal demo snapshot: %v", err)
	}
	if demoSnap.Status != "live" {
		t.Errorf("demo status = %q, want live", demoSnap.Status)
	}
	if len(demoSnap.RecentBlocks) != 12 {
		t.Errorf("demo recentBlocks = %d, want 12", len(demoSnap.RecentBlocks))
	}
	if demoSnap.BlocksPerMin <= 0 {
		t.Errorf("demo blocksPerMin = %v, want > 0", demoSnap.BlocksPerMin)
	}
	if demoSnap.ActivityMix.TotalTx <= 0 || len(demoSnap.ActivityMix.Categories) != 5 {
		t.Errorf("demo activityMix unexpected: %+v", demoSnap.ActivityMix)
	}
}
