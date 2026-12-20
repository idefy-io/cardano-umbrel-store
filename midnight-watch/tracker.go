package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	MaxRingBlocks  = 24
	BackfillBlocks = 12

	errMsgNoEndpoint  = "No connection is set up yet. Open Network Settings to choose a network."
	errMsgAuth        = "Couldn't connect. The Blockfrost key may be missing, wrong, or made for a different network. Open Network Settings to check it."
	errMsgUnreachable = "Couldn't reach Midnight right now. The app will keep trying. If this continues, check your internet connection or your Network Settings."
	monitorOnlyNotice = "Watches the Midnight Network. Doesn't run a Midnight node."
)

type BlockRecord struct {
	Number         uint64             `json:"number"`
	Hash           string             `json:"hash"`
	ParentHash     string             `json:"parentHash"`
	StateRoot      string             `json:"stateRoot"`
	ExtrinsicsRoot string             `json:"extrinsicsRoot"`
	AuraSlot       uint64             `json:"auraSlot,omitempty"`
	TimestampMs    int64              `json:"timestampMs"`
	TimestampISO   string             `json:"timestampIso,omitempty"`
	FinalityState  string             `json:"finalityState"` // "finalized" | "best"
	ExtrinsicCount int                `json:"extrinsicCount"`
	TotalBytes     int                `json:"totalBytes"`
	Extrinsics     []ExtrinsicSummary `json:"extrinsics"`
	ObservedAtMs   int64              `json:"observedAtMs"`
}

type CommitteeMember struct {
	SeatIndex       int    `json:"seatIndex"`
	SidechainPubKey string `json:"sidechainPubKey"`
	SeatType        string `json:"seatType"` // "federated" | "registered"
	AuraKey         string `json:"auraKey,omitempty"`
	GrandpaKey      string `json:"grandpaKey,omitempty"`
	BeefyKey        string `json:"beefyKey,omitempty"`
	IsValid         bool   `json:"isValid"`
}

type CommitteeSnapshot struct {
	Available                bool              `json:"available"`
	SidechainEpoch           uint64            `json:"sidechainEpoch"`
	SidechainSlot            uint64            `json:"sidechainSlot"`
	SidechainNextEpochMs     int64             `json:"sidechainNextEpochMs"`
	MainchainEpoch           uint64            `json:"mainchainEpoch"`
	MainchainSlot            uint64            `json:"mainchainSlot"`
	MainchainNextEpochMs     int64             `json:"mainchainNextEpochMs"`
	FederatedSeats           uint64            `json:"federatedSeats"`
	RegisteredSeats          uint64            `json:"registeredSeats"`
	TotalSeats               uint64            `json:"totalSeats"`
	PermissionedPoolCount    int               `json:"permissionedPoolCount"`
	RegisteredCandidateCount int               `json:"registeredCandidateCount"`
	ActiveCommitteeCount     int               `json:"activeCommitteeCount"`
	Members                  []CommitteeMember `json:"members"`
	RPCSources               []string          `json:"rpcSources"`
	UpdatedAtMs              int64             `json:"updatedAtMs"`
	Error                    string            `json:"error,omitempty"`
}

type StatusSnapshot struct {
	AppVersion        string  `json:"appVersion"`
	Mode              string  `json:"mode"` // always "public-rpc-monitor"
	MonitorOnlyNotice string  `json:"monitorOnlyNotice"`
	Network           string  `json:"network"`
	NetworkLabel      string  `json:"networkLabel"`
	ActiveEndpoint    string  `json:"activeEndpoint"`
	Transport         string  `json:"transport"` // "wss" | "http-poll" | "connecting" | "error"
	Connected         bool    `json:"connected"`
	LastError         string  `json:"lastError,omitempty"`
	LatencyMs         int64   `json:"latencyMs"`
	ChainName         string  `json:"chainName"`
	NodeName          string  `json:"nodeName"`
	NodeVersion       string  `json:"nodeVersion"`
	RuntimeSpecName   string  `json:"runtimeSpecName"`
	RuntimeSpecVer    uint64  `json:"runtimeSpecVersion"`
	LedgerVersion     string  `json:"ledgerVersion"`
	NodePeers         int     `json:"nodePeers"`
	NodeSyncing       bool    `json:"nodeSyncing"`
	BestBlock         uint64  `json:"bestBlock"`
	BestHash          string  `json:"bestHash"`
	FinalizedBlock    uint64  `json:"finalizedBlock"`
	FinalizedHash     string  `json:"finalizedHash"`
	FinalityLagBlocks uint64  `json:"finalityLagBlocks"`
	FinalityLagSec    float64 `json:"finalityLagSec"`
	AvgBlockTimeSec   float64 `json:"avgBlockTimeSec"`
	ExtrinsicsPerMin  float64 `json:"extrinsicsPerMin"`
	SidechainEpoch    uint64  `json:"sidechainEpoch"`
	MainchainEpoch    uint64  `json:"mainchainEpoch"`
	ObservedBlocks    int     `json:"observedBlocks"`
	UpdatedAtMs       int64   `json:"updatedAtMs"`
}

type BlocksResponse struct {
	Network        string        `json:"network"`
	BestBlock      uint64        `json:"bestBlock"`
	FinalizedBlock uint64        `json:"finalizedBlock"`
	Count          int           `json:"count"`
	Blocks         []BlockRecord `json:"blocks"`
}

type Tracker struct {
	settings *SettingsStore

	mu          sync.RWMutex
	status      StatusSnapshot
	blocks      []BlockRecord // sorted descending by Number, capped at MaxRingBlocks
	committee   CommitteeSnapshot
	blockByHash map[uint64]string

	reloadCh chan struct{}
	stopCh   chan struct{}
}

func NewTracker(settings *SettingsStore) *Tracker {
	pub := settings.GetPublic()
	return &Tracker{
		settings: settings,
		status: StatusSnapshot{
			AppVersion:        resolvedAppVersion(),
			Mode:              "public-rpc-monitor",
			MonitorOnlyNotice: monitorOnlyNotice,
			Network:           pub.Network,
			NetworkLabel:      pub.NetworkLabel,
			ActiveEndpoint:    pub.ActiveHTTPURL,
			Transport:         "connecting",
		},
		blockByHash: make(map[uint64]string),
		reloadCh:    make(chan struct{}, 1),
		stopCh:      make(chan struct{}),
	}
}

func (t *Tracker) Start(ctx context.Context) {
	go t.supervisorLoop(ctx)
}

func (t *Tracker) Reload() {
	select {
	case t.reloadCh <- struct{}{}:
	default:
	}
}

func (t *Tracker) SnapshotStatus() StatusSnapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.status
}

func (t *Tracker) SnapshotBlocks() BlocksResponse {
	t.mu.RLock()
	defer t.mu.RUnlock()
	cp := make([]BlockRecord, len(t.blocks))
	copy(cp, t.blocks)
	return BlocksResponse{
		Network:        t.status.Network,
		BestBlock:      t.status.BestBlock,
		FinalizedBlock: t.status.FinalizedBlock,
		Count:          len(cp),
		Blocks:         cp,
	}
}

func (t *Tracker) SnapshotCommittee() CommitteeSnapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()
	cp := t.committee
	if len(t.committee.Members) > 0 {
		cp.Members = make([]CommitteeMember, len(t.committee.Members))
		copy(cp.Members, t.committee.Members)
	}
	if len(t.committee.RPCSources) > 0 {
		cp.RPCSources = make([]string, len(t.committee.RPCSources))
		copy(cp.RPCSources, t.committee.RPCSources)
	}
	return cp
}

func (t *Tracker) resetStateForSettings(pub PublicSettings) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.blocks = nil
	t.blockByHash = make(map[uint64]string)
	t.committee = CommitteeSnapshot{}
	t.status = StatusSnapshot{
		AppVersion:        resolvedAppVersion(),
		Mode:              "public-rpc-monitor",
		MonitorOnlyNotice: monitorOnlyNotice,
		Network:           pub.Network,
		NetworkLabel:      pub.NetworkLabel,
		ActiveEndpoint:    pub.ActiveHTTPURL,
		Transport:         "connecting",
		UpdatedAtMs:       time.Now().UnixMilli(),
	}
}

func (t *Tracker) supervisorLoop(ctx context.Context) {
	for {
		runCtx, cancel := context.WithCancel(ctx)
		st := t.settings.GetStored()
		pub := t.settings.GetPublic()
		t.resetStateForSettings(pub)

		done := make(chan struct{})
		go func() {
			defer close(done)
			t.runSession(runCtx, st, pub)
		}()

		select {
		case <-ctx.Done():
			cancel()
			<-done
			return
		case <-t.reloadCh:
			cancel()
			<-done
		}
	}
}

func (t *Tracker) runSession(ctx context.Context, st StoredSettings, pub PublicSettings) {
	wsURL, httpURL := resolveEndpoints(st)
	if httpURL == "" && wsURL == "" {
		t.setError("error", errMsgNoEndpoint)
		<-ctx.Done()
		return
	}
	if pub.RequiresToken && strings.TrimSpace(st.BlockfrostToken) == "" {
		t.setError("error", fmt.Sprintf("%s needs a free Blockfrost key. Open Network Settings to add one.", pub.NetworkLabel))
		<-ctx.Done()
		return
	}

	rpc := NewRPCClient(httpURL, st.BlockfrostToken)

	// Initial metadata, committee, and backfill.
	t.refreshMetadata(ctx, rpc)
	t.refreshCommittee(ctx, rpc)
	t.backfillRecentBlocks(ctx, rpc)

	// Periodic metadata + committee refresh loop.
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				t.refreshMetadata(ctx, rpc)
				t.refreshCommittee(ctx, rpc)
			}
		}
	}()

	// Stream live heads over WebSocket with exponential backoff + HTTP poll fallback.
	backoff := 2 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		if wsURL != "" {
			err := t.streamWS(ctx, wsURL, st.BlockfrostToken, rpc)
			if ctx.Err() != nil {
				return
			}
			log.Printf("wss stream ended (%v); falling back to HTTP poll for %s", err, backoff)
			t.setTransport("http-poll", err.Error())
		} else {
			t.setTransport("http-poll", "")
		}

		// Poll HTTP during backoff window so UI stays live even if WSS drops.
		pollUntil := time.NewTimer(backoff)
		pollTick := time.NewTicker(3 * time.Second)
	pollLoop:
		for {
			select {
			case <-ctx.Done():
				pollUntil.Stop()
				pollTick.Stop()
				return
			case <-pollUntil.C:
				pollTick.Stop()
				break pollLoop
			case <-pollTick.C:
				t.pollHeadsHTTP(ctx, rpc)
			}
		}
		if backoff < 30*time.Second {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
}

func userFacingErrorMsg(msg string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return ""
	}
	if msg == errMsgNoEndpoint || msg == errMsgAuth || msg == errMsgUnreachable {
		return msg
	}
	if strings.Contains(msg, "needs a free Blockfrost key") {
		return msg
	}
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "authentication required") ||
		strings.Contains(lower, "http 401") ||
		strings.Contains(lower, "http 403") ||
		strings.Contains(lower, "unauthorized") ||
		strings.Contains(lower, "forbidden") ||
		strings.Contains(lower, "project token") {
		return errMsgAuth
	}
	return errMsgUnreachable
}

func (t *Tracker) setError(transport, msg string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.status.Transport = transport
	t.status.Connected = false
	t.status.LastError = userFacingErrorMsg(msg)
	t.status.UpdatedAtMs = time.Now().UnixMilli()
}

func (t *Tracker) setTransport(transport, errMsg string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.status.Transport = transport
	if errMsg != "" {
		t.status.LastError = userFacingErrorMsg(errMsg)
	}
	t.status.UpdatedAtMs = time.Now().UnixMilli()
}

func (t *Tracker) refreshMetadata(ctx context.Context, rpc *RPCClient) {
	var chainName, nodeName, nodeVersion, ledgerVer string
	var health SystemHealth
	var rt RuntimeVersion

	rtt, err := rpc.Call(ctx, "system_chain", nil, &chainName)
	if err != nil {
		t.setError("error", err.Error())
		return
	}
	_, _ = rpc.Call(ctx, "system_name", nil, &nodeName)
	_, _ = rpc.Call(ctx, "system_version", nil, &nodeVersion)
	_, _ = rpc.Call(ctx, "system_health", nil, &health)
	_, _ = rpc.Call(ctx, "state_getRuntimeVersion", nil, &rt)
	_, _ = rpc.Call(ctx, "midnight_ledgerVersion", nil, &ledgerVer)

	t.mu.Lock()
	t.status.Connected = true
	t.status.LastError = ""
	t.status.LatencyMs = rtt
	t.status.ChainName = chainName
	t.status.NodeName = nodeName
	t.status.NodeVersion = nodeVersion
	t.status.RuntimeSpecName = rt.SpecName
	t.status.RuntimeSpecVer = rt.SpecVersion
	t.status.LedgerVersion = ledgerVer
	t.status.NodePeers = health.Peers
	t.status.NodeSyncing = health.IsSyncing
	t.status.UpdatedAtMs = time.Now().UnixMilli()
	t.mu.Unlock()
}

func (t *Tracker) refreshCommittee(ctx context.Context, rpc *RPCClient) {
	var scStatus SidechainStatus
	if _, err := rpc.Call(ctx, "sidechain_getStatus", nil, &scStatus); err != nil {
		t.mu.Lock()
		t.committee.Error = err.Error()
		t.committee.UpdatedAtMs = time.Now().UnixMilli()
		t.mu.Unlock()
		return
	}

	sources := []string{"sidechain_getStatus"}
	var dParam DParameter
	hasDParam := false
	if _, err := rpc.Call(ctx, "systemParameters_getDParameter", nil, &dParam); err == nil {
		hasDParam = true
		sources = append(sources, "systemParameters_getDParameter")
	}

	var ariadne AriadneParametersResponse
	hasAriadne := false
	if _, err := rpc.Call(ctx, "systemParameters_getAriadneParameters", []any{scStatus.Mainchain.Epoch}, &ariadne); err == nil {
		hasAriadne = true
		sources = append(sources, "systemParameters_getAriadneParameters")
		if !hasDParam {
			dParam = ariadne.DParameter
			hasDParam = true
		}
	}

	var epochComm EpochCommitteeResponse
	hasEpochComm := false
	if _, err := rpc.Call(ctx, "sidechain_getEpochCommittee", []any{scStatus.Sidechain.Epoch}, &epochComm); err == nil {
		hasEpochComm = true
		sources = append(sources, "sidechain_getEpochCommittee")
	}

	snap := parseCommitteeSnapshot(scStatus, dParam, hasDParam, ariadne, hasAriadne, epochComm, hasEpochComm, sources)

	t.mu.Lock()
	t.committee = snap
	t.status.SidechainEpoch = scStatus.Sidechain.Epoch
	t.status.MainchainEpoch = scStatus.Mainchain.Epoch
	t.mu.Unlock()
}

func parseCommitteeSnapshot(
	scStatus SidechainStatus,
	dParam DParameter,
	hasDParam bool,
	ariadne AriadneParametersResponse,
	hasAriadne bool,
	epochComm EpochCommitteeResponse,
	hasEpochComm bool,
	sources []string,
) CommitteeSnapshot {
	permByKey := make(map[string]AriadnePermissionedCandidate)
	if hasAriadne {
		for _, c := range ariadne.PermissionedCandidates {
			permByKey[strings.ToLower(c.SidechainPublicKey)] = c
		}
	}

	members := make([]CommitteeMember, 0, len(epochComm.Committee))
	if hasEpochComm {
		for i, m := range epochComm.Committee {
			keyLower := strings.ToLower(m.SidechainPubKey)
			cm := CommitteeMember{
				SeatIndex:       i + 1,
				SidechainPubKey: m.SidechainPubKey,
				SeatType:        "registered",
				IsValid:         true,
			}
			if pc, ok := permByKey[keyLower]; ok {
				cm.SeatType = "federated"
				cm.AuraKey = pc.Keys["aura"]
				cm.GrandpaKey = pc.Keys["gran"]
				cm.BeefyKey = pc.Keys["beef"]
				cm.IsValid = pc.IsValid
			} else if dParam.NumRegisteredCandidates == 0 && dParam.NumPermissionedCandidates > 0 {
				cm.SeatType = "federated"
			}
			members = append(members, cm)
		}
	}

	fedSeats := dParam.NumPermissionedCandidates
	regSeats := dParam.NumRegisteredCandidates
	if !hasDParam && len(members) > 0 {
		for _, m := range members {
			if m.SeatType == "federated" {
				fedSeats++
			} else {
				regSeats++
			}
		}
	}

	return CommitteeSnapshot{
		Available:                hasDParam || hasEpochComm || hasAriadne,
		SidechainEpoch:           scStatus.Sidechain.Epoch,
		SidechainSlot:            scStatus.Sidechain.Slot,
		SidechainNextEpochMs:     scStatus.Sidechain.NextEpochTimestamp,
		MainchainEpoch:           scStatus.Mainchain.Epoch,
		MainchainSlot:            scStatus.Mainchain.Slot,
		MainchainNextEpochMs:     scStatus.Mainchain.NextEpochTimestamp,
		FederatedSeats:           fedSeats,
		RegisteredSeats:          regSeats,
		TotalSeats:               fedSeats + regSeats,
		PermissionedPoolCount:    len(ariadne.PermissionedCandidates),
		RegisteredCandidateCount: len(ariadne.CandidateRegistrations),
		ActiveCommitteeCount:     len(members),
		Members:                  members,
		RPCSources:               sources,
		UpdatedAtMs:              time.Now().UnixMilli(),
	}
}

func (t *Tracker) backfillRecentBlocks(ctx context.Context, rpc *RPCClient) {
	var finHash string
	if _, err := rpc.Call(ctx, "chain_getFinalizedHead", nil, &finHash); err == nil && finHash != "" {
		var finHdr SubstrateHeader
		if _, err := rpc.Call(ctx, "chain_getHeader", []any{finHash}, &finHdr); err == nil {
			if finNum, err := parseHexUint64(finHdr.Number); err == nil {
				t.recordFinalized(finNum, finHash)
			}
		}
	}

	var bestHdr SubstrateHeader
	if _, err := rpc.Call(ctx, "chain_getHeader", nil, &bestHdr); err != nil {
		return
	}
	bestNum, err := parseHexUint64(bestHdr.Number)
	if err != nil || bestNum == 0 {
		return
	}

	start := uint64(0)
	if bestNum >= BackfillBlocks-1 {
		start = bestNum - (BackfillBlocks - 1)
	}
	for n := start; n <= bestNum; n++ {
		if ctx.Err() != nil {
			return
		}
		t.fetchAndRecordBlockByNumber(ctx, rpc, n)
	}
}

func (t *Tracker) pollHeadsHTTP(ctx context.Context, rpc *RPCClient) {
	var finHash string
	if rtt, err := rpc.Call(ctx, "chain_getFinalizedHead", nil, &finHash); err == nil && finHash != "" {
		var finHdr SubstrateHeader
		if _, err := rpc.Call(ctx, "chain_getHeader", []any{finHash}, &finHdr); err == nil {
			if finNum, err := parseHexUint64(finHdr.Number); err == nil {
				t.recordFinalized(finNum, finHash)
			}
		}
		t.mu.Lock()
		t.status.Connected = true
		t.status.LatencyMs = rtt
		t.mu.Unlock()
	}

	var bestHdr SubstrateHeader
	if _, err := rpc.Call(ctx, "chain_getHeader", nil, &bestHdr); err == nil {
		if bestNum, err := parseHexUint64(bestHdr.Number); err == nil && bestNum > 0 {
			t.fetchAndRecordBlockByNumber(ctx, rpc, bestNum)
		}
	}
}

func (t *Tracker) fetchAndRecordBlockByNumber(ctx context.Context, rpc *RPCClient, num uint64) {
	var blockHash string
	rtt, err := rpc.Call(ctx, "chain_getBlockHash", []any{num}, &blockHash)
	if err != nil || blockHash == "" {
		return
	}
	var signed SubstrateSignedBlock
	if _, err := rpc.Call(ctx, "chain_getBlock", []any{blockHash}, &signed); err != nil {
		return
	}
	rec := buildBlockRecord(num, blockHash, signed)
	t.recordBlock(rec, rtt)
}

func buildBlockRecord(num uint64, blockHash string, signed SubstrateSignedBlock) BlockRecord {
	hdr := signed.Block.Header
	slot, _ := extractAuraSlot(hdr.Digest.Logs)
	tsMs, hasTS := extractTimestampMs(signed.Block.Extrinsics)
	tsISO := ""
	if hasTS {
		tsISO = time.UnixMilli(tsMs).UTC().Format(time.RFC3339)
	}
	exts := summarizeExtrinsics(signed.Block.Extrinsics)
	totalBytes := 0
	for _, e := range exts {
		totalBytes += e.SizeBytes
	}
	return BlockRecord{
		Number:         num,
		Hash:           blockHash,
		ParentHash:     hdr.ParentHash,
		StateRoot:      hdr.StateRoot,
		ExtrinsicsRoot: hdr.ExtrinsicsRoot,
		AuraSlot:       slot,
		TimestampMs:    tsMs,
		TimestampISO:   tsISO,
		FinalityState:  "best",
		ExtrinsicCount: len(exts),
		TotalBytes:     totalBytes,
		Extrinsics:     exts,
		ObservedAtMs:   time.Now().UnixMilli(),
	}
}

func (t *Tracker) recordBlock(rec BlockRecord, rttMs int64) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if rec.Number <= t.status.FinalizedBlock && t.status.FinalizedBlock > 0 {
		rec.FinalityState = "finalized"
	} else {
		rec.FinalityState = "best"
	}

	replaced := false
	for i := range t.blocks {
		if t.blocks[i].Number == rec.Number {
			t.blocks[i] = rec
			replaced = true
			break
		}
	}
	if !replaced {
		t.blocks = append(t.blocks, rec)
	}
	sort.Slice(t.blocks, func(i, j int) bool {
		return t.blocks[i].Number > t.blocks[j].Number
	})
	if len(t.blocks) > MaxRingBlocks {
		t.blocks = t.blocks[:MaxRingBlocks]
	}

	if rec.Number >= t.status.BestBlock {
		t.status.BestBlock = rec.Number
		t.status.BestHash = rec.Hash
	}
	if rttMs > 0 {
		t.status.LatencyMs = rttMs
	}
	t.status.Connected = true
	t.status.ObservedBlocks = len(t.blocks)
	t.recomputeDerivedMetricsLocked()
	t.status.UpdatedAtMs = time.Now().UnixMilli()
}

func (t *Tracker) recordFinalized(finNum uint64, finHash string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if finNum >= t.status.FinalizedBlock {
		t.status.FinalizedBlock = finNum
		if finHash != "" {
			t.status.FinalizedHash = finHash
		}
	}
	for i := range t.blocks {
		if t.blocks[i].Number <= t.status.FinalizedBlock {
			t.blocks[i].FinalityState = "finalized"
		} else {
			t.blocks[i].FinalityState = "best"
		}
	}
	t.recomputeDerivedMetricsLocked()
	t.status.UpdatedAtMs = time.Now().UnixMilli()
}

func (t *Tracker) recomputeDerivedMetricsLocked() {
	if t.status.BestBlock >= t.status.FinalizedBlock && t.status.FinalizedBlock > 0 {
		t.status.FinalityLagBlocks = t.status.BestBlock - t.status.FinalizedBlock
	} else {
		t.status.FinalityLagBlocks = 0
	}

	// Compute average block time & extrinsics/min from real on-chain timestamps.
	var validTS []BlockRecord
	for _, b := range t.blocks {
		if b.TimestampMs > 0 {
			validTS = append(validTS, b)
		}
	}
	if len(validTS) >= 2 {
		// validTS is sorted descending by Number.
		newest := validTS[0]
		oldest := validTS[len(validTS)-1]
		blockSpan := float64(newest.Number - oldest.Number)
		timeSpanSec := float64(newest.TimestampMs-oldest.TimestampMs) / 1000.0
		if blockSpan > 0 && timeSpanSec > 0 {
			t.status.AvgBlockTimeSec = round1(timeSpanSec / blockSpan)
			totalExts := 0
			for _, b := range validTS {
				totalExts += b.ExtrinsicCount
			}
			t.status.ExtrinsicsPerMin = round1(float64(totalExts) / (timeSpanSec / 60.0))
		}
	}

	// Finality lag in seconds: exact timestamp delta if both blocks are in ring, else lagBlocks * avgBlockTime.
	var bestTS, finTS int64
	for _, b := range t.blocks {
		if b.Number == t.status.BestBlock {
			bestTS = b.TimestampMs
		}
		if b.Number == t.status.FinalizedBlock {
			finTS = b.TimestampMs
		}
	}
	if bestTS > 0 && finTS > 0 && bestTS >= finTS {
		t.status.FinalityLagSec = round1(float64(bestTS-finTS) / 1000.0)
	} else if t.status.AvgBlockTimeSec > 0 {
		t.status.FinalityLagSec = round1(float64(t.status.FinalityLagBlocks) * t.status.AvgBlockTimeSec)
	} else {
		t.status.FinalityLagSec = 0
	}
}

func round1(v float64) float64 {
	return float64(int64(v*10+0.5)) / 10.0
}

type wsEnvelope struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Params struct {
		Subscription string          `json:"subscription"`
		Result       json.RawMessage `json:"result"`
	} `json:"params"`
}

func (t *Tracker) streamWS(ctx context.Context, wsURL, token string, rpc *RPCClient) error {
	hdr := http.Header{}
	hdr.Set("User-Agent", "idefy-midnight-watch/"+resolvedAppVersion())
	if strings.TrimSpace(token) != "" {
		hdr.Set("project_id", strings.TrimSpace(token))
	}
	dialer := websocket.Dialer{
		HandshakeTimeout: 12 * time.Second,
	}
	conn, resp, err := dialer.DialContext(ctx, wsURL, hdr)
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return fmt.Errorf("WSS HTTP %d: authentication required (check Blockfrost project token)", resp.StatusCode)
		}
		return err
	}
	defer conn.Close()

	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	if err := conn.WriteJSON(rpcRequest{JSONRPC: "2.0", ID: 1, Method: "chain_subscribeNewHeads", Params: []any{}}); err != nil {
		return err
	}
	if err := conn.WriteJSON(rpcRequest{JSONRPC: "2.0", ID: 2, Method: "chain_subscribeFinalizedHeads", Params: []any{}}); err != nil {
		return err
	}

	t.mu.Lock()
	t.status.Transport = "wss"
	t.status.Connected = true
	t.status.LastError = ""
	t.status.UpdatedAtMs = time.Now().UnixMilli()
	t.mu.Unlock()

	for {
		_ = conn.SetReadDeadline(time.Now().Add(45 * time.Second))
		_, msg, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		var env wsEnvelope
		if err := json.Unmarshal(msg, &env); err != nil {
			continue
		}
		switch env.Method {
		case "chain_newHead":
			var hdr SubstrateHeader
			if err := json.Unmarshal(env.Params.Result, &hdr); err == nil {
				if num, err := parseHexUint64(hdr.Number); err == nil && num > 0 {
					go t.fetchAndRecordBlockByNumber(ctx, rpc, num)
				}
			}
		case "chain_finalizedHead":
			var hdr SubstrateHeader
			if err := json.Unmarshal(env.Params.Result, &hdr); err == nil {
				if num, err := parseHexUint64(hdr.Number); err == nil && num > 0 {
					go func(n uint64) {
						var fh string
						_, _ = rpc.Call(ctx, "chain_getBlockHash", []any{n}, &fh)
						t.recordFinalized(n, fh)
					}(num)
				}
			}
		}
	}
}
