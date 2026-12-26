package main

import (
	"context"
	"fmt"
	"log"
	"math"
	"math/big"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	ouroboros "github.com/blinklabs-io/gouroboros"
	"github.com/blinklabs-io/gouroboros/ledger/common"
	"github.com/blinklabs-io/gouroboros/protocol/chainsync"
	pcommon "github.com/blinklabs-io/gouroboros/protocol/common"
	"github.com/blinklabs-io/gouroboros/protocol/localtxmonitor"
)

const (
	blockFlowWindowSize  = 12
	blockFlowMixWindow   = 6
	blockFlowMaxTxPerBlk = 50
	blockFlowMaxAssetsTx = 6
	cardanoMaxBlockBytes = 90112
	defaultMainnetMagic  = 764824073
	defaultPreprodMagic  = 1
	defaultPreviewMagic  = 2
)

// Category keys used across API and UI.
const (
	CatDeFiDEX    = "defi_dex"
	CatStablecoin = "stablecoin"
	CatStakingGov = "staking_gov"
	CatNFTCNFT    = "nft_cnft"
	CatNativeADA  = "native_ada"
)

var categoryOrder = []string{
	CatNativeADA,
	CatDeFiDEX,
	CatStablecoin,
	CatStakingGov,
	CatNFTCNFT,
}

type categoryMeta struct {
	Label    string
	LongName string
	Subtitle string
}

var categoryInfo = map[string]categoryMeta{
	CatNativeADA:  {Label: "Native ADA", LongName: "Native ADA transfers", Subtitle: ""},
	CatDeFiDEX:    {Label: "DeFi / DEX", LongName: "DeFi / DEX Plutus scripts", Subtitle: "Minswap · Sundae · WingRiders · Plutus"},
	CatStablecoin: {Label: "Stablecoin", LongName: "Stablecoin bundles", Subtitle: "USDM · DJED · iUSD · USDA"},
	CatStakingGov: {Label: "Staking / Gov", LongName: "Staking / Governance certs", Subtitle: "Delegation · Conway DRep"},
	CatNFTCNFT:    {Label: "NFT / CNFT", LongName: "NFTs / CNFTs", Subtitle: "CIP-25 · CIP-68"},
}

type DecodedAsset struct {
	Name        string `json:"name"`
	PolicyShort string `json:"policyShort"`
	Quantity    string `json:"quantity"`
}

type DecodedTx struct {
	Hash          string         `json:"hash"`
	ShortHash     string         `json:"shortHash"`
	Category      string         `json:"category"`
	CategoryLabel string         `json:"categoryLabel"`
	Summary       string         `json:"summary"`
	Lovelace      uint64         `json:"lovelace"`
	FeeLovelace   uint64         `json:"feeLovelace"`
	OutputCount   int            `json:"outputCount"`
	Assets        []DecodedAsset `json:"assets"`
}

type SealedBlock struct {
	BlockNumber      uint64            `json:"blockNumber"`
	Slot             uint64            `json:"slot"`
	Hash             string            `json:"hash"`
	Era              string            `json:"era"`
	SizeBytes        uint64            `json:"sizeBytes"`
	MaxBlockBytes    uint64            `json:"maxBlockBytes"`
	SealedAt         int64             `json:"sealedAt"`
	TxCount          int               `json:"txCount"`
	TotalLovelace    uint64            `json:"totalLovelace"`
	DistinctAssets   int               `json:"distinctAssets"`
	CategoryCounts   map[string]int    `json:"categoryCounts"`
	CategoryLovelace map[string]uint64 `json:"categoryLovelace"`
	Transactions     []DecodedTx       `json:"transactions"`
}

type CategoryMixItem struct {
	Category     string  `json:"category"`
	Label        string  `json:"label"`
	LongName     string  `json:"longName"`
	Subtitle     string  `json:"subtitle,omitempty"`
	TxCount      int     `json:"txCount"`
	Lovelace     uint64  `json:"lovelace"`
	SharePct     float64 `json:"sharePct"`
	TxSharePct   float64 `json:"txSharePct"`
	AssetBundles int     `json:"assetBundles"`
}

type ActivityMix struct {
	BlockCount     int               `json:"blockCount"`
	TotalTx        int               `json:"totalTx"`
	TotalLovelace  uint64            `json:"totalLovelace"`
	DistinctAssets int               `json:"distinctAssets"`
	Categories     []CategoryMixItem `json:"categories"`
}

type BlockFlowSnapshot struct {
	Status           string        `json:"status"`
	Protocol         string        `json:"protocol"`
	SocketPath       string        `json:"socketPath"`
	NetworkMagic     uint32        `json:"networkMagic"`
	ExternalAPICalls int           `json:"externalApiCalls"`
	WindowSize       int           `json:"windowSize"`
	BlocksPerMin     float64       `json:"blocksPerMin"`
	AvgIntervalSec   float64       `json:"avgIntervalSec"`
	MempoolPending   *int          `json:"mempoolPending"`
	RecentBlocks     []SealedBlock `json:"recentBlocks"`
	ActivityMix      ActivityMix   `json:"activityMix"`
	UpdatedAt        string        `json:"updatedAt"`
	LastError        string        `json:"lastError,omitempty"`
}

type BlockFlowService struct {
	socketPath   string
	networkMagic uint32
	demoMode     bool

	mu             sync.RWMutex
	status         string
	blocks         []SealedBlock // newest first, capped at blockFlowWindowSize
	mempoolPending *int
	lastError      string
	updatedAt      time.Time
}

func NewBlockFlowService(socketPath string, networkMagic uint32, demoMode bool) *BlockFlowService {
	svc := &BlockFlowService{
		socketPath:   socketPath,
		networkMagic: networkMagic,
		demoMode:     demoMode,
		status:       "warming",
		blocks:       make([]SealedBlock, 0, blockFlowWindowSize),
		updatedAt:    time.Now().UTC(),
	}
	if demoMode {
		svc.seedDemoBlocks(time.Now().UTC())
	}
	return svc
}

// Start launches the background tip-following LocalChainSync worker.
// In demo mode it is a no-op since deterministic blocks are already seeded.
func (b *BlockFlowService) Start(ctx context.Context) {
	if b.demoMode {
		log.Printf("blockflow: IDEFY_BLOCKFLOW_DEMO=1 active (seeded %d local preview blocks; externalApiCalls=0)", blockFlowWindowSize)
		return
	}
	go b.runLoop(ctx)
}

func (b *BlockFlowService) runLoop(ctx context.Context) {
	backoff := 1 * time.Second
	const maxBackoff = 30 * time.Second

	for {
		if ctx.Err() != nil {
			return
		}
		err := b.runSession(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			b.setDisconnected(err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

func (b *BlockFlowService) runSession(ctx context.Context) error {
	if _, err := os.Stat(b.socketPath); err != nil {
		return fmt.Errorf("node socket unavailable at %s: %w", b.socketPath, err)
	}

	errChan := make(chan error, 4)

	csCfg := chainsync.NewConfig(
		chainsync.WithRollForwardFunc(func(_ chainsync.CallbackContext, _ uint, blockData any, _ chainsync.Tip) error {
			blk, ok := blockData.(common.Block)
			if !ok {
				return nil
			}
			sealed := decodeBlock(blk, time.Now().UTC())
			b.recordBlock(sealed)
			return nil
		}),
		chainsync.WithRollBackwardFunc(func(_ chainsync.CallbackContext, point pcommon.Point, _ chainsync.Tip) error {
			b.handleRollback(point.Slot)
			return nil
		}),
	)

	ltmCfg := localtxmonitor.NewConfig(
		localtxmonitor.WithAcquireTimeout(3*time.Second),
		localtxmonitor.WithQueryTimeout(3*time.Second),
	)

	conn, err := ouroboros.NewConnection(
		ouroboros.WithNodeToNode(false),
		ouroboros.WithNetworkMagic(b.networkMagic),
		ouroboros.WithErrorChan(errChan),
		ouroboros.WithChainSyncConfig(csCfg),
		ouroboros.WithLocalTxMonitorConfig(ltmCfg),
	)
	if err != nil {
		return fmt.Errorf("ouroboros init: %w", err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()

	if err := conn.DialTimeout("unix", b.socketPath, 5*time.Second); err != nil {
		return fmt.Errorf("dial %s: %w", b.socketPath, err)
	}

	// Start at current chain tip — NEVER sync from genesis.
	tip, err := conn.ChainSync().Client.GetCurrentTip()
	if err != nil {
		return fmt.Errorf("get current tip: %w", err)
	}

	b.setWarming()

	if err := conn.ChainSync().Client.Sync([]pcommon.Point{tip.Point}); err != nil {
		return fmt.Errorf("chainsync start at tip slot %d: %w", tip.Point.Slot, err)
	}

	// Optional non-blocking LocalTxMonitor poller (every 5s).
	sessionCtx, cancelSession := context.WithCancel(ctx)
	defer cancelSession()
	go b.pollMempool(sessionCtx, conn)

	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-errChan:
		return err
	}
}

func (b *BlockFlowService) pollMempool(ctx context.Context, conn *ouroboros.Connection) {
	if conn.LocalTxMonitor() == nil || conn.LocalTxMonitor().Client == nil {
		return
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			client := conn.LocalTxMonitor().Client
			if err := client.Acquire(); err != nil {
				b.setMempool(nil)
				continue
			}
			_, _, numTxs, err := client.GetSizes()
			_ = client.Release()
			if err != nil {
				b.setMempool(nil)
				continue
			}
			n := int(numTxs)
			b.setMempool(&n)
		}
	}
}

func (b *BlockFlowService) setWarming() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.blocks) > 0 {
		b.status = "live"
	} else {
		b.status = "warming"
	}
	b.lastError = ""
	b.updatedAt = time.Now().UTC()
}

func (b *BlockFlowService) setDisconnected(msg string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.blocks) == 0 {
		b.status = "warming"
	} else {
		b.status = "disconnected"
	}
	b.lastError = msg
	b.mempoolPending = nil
	b.updatedAt = time.Now().UTC()
}

func (b *BlockFlowService) setMempool(n *int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.mempoolPending = n
}

func (b *BlockFlowService) recordBlock(blk SealedBlock) {
	b.mu.Lock()
	defer b.mu.Unlock()

	for i, existing := range b.blocks {
		if existing.Hash == blk.Hash || (blk.BlockNumber > 0 && existing.BlockNumber == blk.BlockNumber) {
			b.blocks[i] = blk
			b.status = "live"
			b.lastError = ""
			b.updatedAt = time.Now().UTC()
			return
		}
	}

	b.blocks = append([]SealedBlock{blk}, b.blocks...)
	if len(b.blocks) > blockFlowWindowSize {
		b.blocks = b.blocks[:blockFlowWindowSize]
	}
	b.status = "live"
	b.lastError = ""
	b.updatedAt = time.Now().UTC()
}

func (b *BlockFlowService) handleRollback(slot uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	kept := b.blocks[:0]
	for _, blk := range b.blocks {
		if blk.Slot <= slot {
			kept = append(kept, blk)
		}
	}
	b.blocks = kept
	b.updatedAt = time.Now().UTC()
}

// Snapshot returns a thread-safe, JSON-ready snapshot for GET /api/blocks.
func (b *BlockFlowService) Snapshot() BlockFlowSnapshot {
	b.mu.RLock()
	defer b.mu.RUnlock()

	recent := make([]SealedBlock, len(b.blocks))
	copy(recent, b.blocks)

	var mp *int
	if b.mempoolPending != nil {
		v := *b.mempoolPending
		mp = &v
	}

	bpm, avgSec := computeBlockRates(recent)
	mix := computeActivityMix(recent, blockFlowMixWindow)

	return BlockFlowSnapshot{
		Status:           b.status,
		Protocol:         "Ouroboros LocalChainSync",
		SocketPath:       b.socketPath,
		NetworkMagic:     b.networkMagic,
		ExternalAPICalls: 0,
		WindowSize:       blockFlowWindowSize,
		BlocksPerMin:     bpm,
		AvgIntervalSec:   avgSec,
		MempoolPending:   mp,
		RecentBlocks:     recent,
		ActivityMix:      mix,
		UpdatedAt:        b.updatedAt.UTC().Format(time.RFC3339),
		LastError:        b.lastError,
	}
}

func computeBlockRates(blocks []SealedBlock) (blocksPerMin float64, avgIntervalSec float64) {
	if len(blocks) < 2 {
		return 0, 0
	}
	newest := blocks[0].SealedAt
	oldest := blocks[len(blocks)-1].SealedAt
	span := float64(newest - oldest)
	if span <= 0 {
		return 0, 0
	}
	intervals := float64(len(blocks) - 1)
	avgSec := span / intervals
	bpm := 60.0 / avgSec
	return math.Round(bpm*10) / 10, math.Round(avgSec*10) / 10
}

func computeActivityMix(blocks []SealedBlock, maxBlocks int) ActivityMix {
	limit := len(blocks)
	if limit > maxBlocks {
		limit = maxBlocks
	}
	slice := blocks[:limit]

	counts := make(map[string]int, len(categoryOrder))
	lovelace := make(map[string]uint64, len(categoryOrder))
	bundles := make(map[string]int, len(categoryOrder))
	var totalTx int
	var totalLov uint64
	distinctAssets := 0

	for _, blk := range slice {
		totalTx += blk.TxCount
		totalLov += blk.TotalLovelace
		distinctAssets += blk.DistinctAssets
		for k, v := range blk.CategoryCounts {
			counts[k] += v
		}
		for k, v := range blk.CategoryLovelace {
			lovelace[k] += v
		}
		for _, tx := range blk.Transactions {
			if len(tx.Assets) > 0 {
				bundles[tx.Category] += len(tx.Assets)
			}
		}
	}

	items := make([]CategoryMixItem, 0, len(categoryOrder))
	for _, cat := range categoryOrder {
		meta := categoryInfo[cat]
		var sharePct float64
		if totalLov > 0 {
			sharePct = math.Round((float64(lovelace[cat])/float64(totalLov))*1000) / 10
		}
		var txSharePct float64
		if totalTx > 0 {
			txSharePct = math.Round((float64(counts[cat])/float64(totalTx))*1000) / 10
		}
		items = append(items, CategoryMixItem{
			Category:     cat,
			Label:        meta.Label,
			LongName:     meta.LongName,
			Subtitle:     meta.Subtitle,
			TxCount:      counts[cat],
			Lovelace:     lovelace[cat],
			SharePct:     sharePct,
			TxSharePct:   txSharePct,
			AssetBundles: bundles[cat],
		})
	}

	return ActivityMix{
		BlockCount:     limit,
		TotalTx:        totalTx,
		TotalLovelace:  totalLov,
		DistinctAssets: distinctAssets,
		Categories:     items,
	}
}

// ---------- Local CBOR Block & Transaction Decoder ----------

type txAssetFact struct {
	PolicyHex string
	RawName   []byte
	Quantity  uint64
	IsMint    bool
}

type txFacts struct {
	Hash             string
	Lovelace         uint64
	FeeLovelace      uint64
	OutputCount      int
	HasPlutusScript  bool
	PlutusVersion    string
	HasRedeemers     bool
	HasStakingCerts  bool
	HasGovernance    bool
	HasWithdrawals   bool
	HasCIP25Metadata bool
	HasCIP68NFT      bool
	Assets           []txAssetFact
}

func decodeBlock(blk common.Block, sealedAt time.Time) SealedBlock {
	sizeBytes := uint64(len(blk.Cbor()))
	if sizeBytes == 0 {
		sizeBytes = blk.BlockBodySize()
	}

	eraName := "Conway"
	if e := blk.Era(); e.Name != "" {
		eraName = e.Name
	}

	txs := blk.Transactions()
	catCounts := map[string]int{
		CatNativeADA:  0,
		CatDeFiDEX:    0,
		CatStablecoin: 0,
		CatStakingGov: 0,
		CatNFTCNFT:    0,
	}
	catLovelace := map[string]uint64{
		CatNativeADA:  0,
		CatDeFiDEX:    0,
		CatStablecoin: 0,
		CatStakingGov: 0,
		CatNFTCNFT:    0,
	}

	var totalLovelace uint64
	distinctAssetKeys := make(map[string]struct{})
	decoded := make([]DecodedTx, 0, min(len(txs), blockFlowMaxTxPerBlk))

	for _, tx := range txs {
		facts := extractTxFacts(tx, distinctAssetKeys)
		dtx := classifyTxFacts(facts)
		totalLovelace += dtx.Lovelace
		catCounts[dtx.Category]++
		catLovelace[dtx.Category] += dtx.Lovelace
		if len(decoded) < blockFlowMaxTxPerBlk {
			decoded = append(decoded, dtx)
		}
	}

	return SealedBlock{
		BlockNumber:      blk.BlockNumber(),
		Slot:             blk.SlotNumber(),
		Hash:             blk.Hash().String(),
		Era:              eraName,
		SizeBytes:        sizeBytes,
		MaxBlockBytes:    cardanoMaxBlockBytes,
		SealedAt:         sealedAt.Unix(),
		TxCount:          len(txs),
		TotalLovelace:    totalLovelace,
		DistinctAssets:   len(distinctAssetKeys),
		CategoryCounts:   catCounts,
		CategoryLovelace: catLovelace,
		Transactions:     decoded,
	}
}

func bigIntToUint64(v *big.Int) uint64 {
	if v == nil || v.Sign() <= 0 {
		return 0
	}
	if !v.IsUint64() {
		return math.MaxUint64
	}
	return v.Uint64()
}

func extractTxFacts(tx common.Transaction, distinctAssets map[string]struct{}) txFacts {
	f := txFacts{
		Hash:        tx.Hash().String(),
		FeeLovelace: bigIntToUint64(tx.Fee()),
	}

	outputs := tx.Outputs()
	f.OutputCount = len(outputs)
	assetTotals := make(map[string]*txAssetFact)

	for _, out := range outputs {
		f.Lovelace += bigIntToUint64(out.Amount())
		if ma := out.Assets(); ma != nil {
			for _, policy := range ma.Policies() {
				pHex := policy.String()
				for _, assetName := range ma.Assets(policy) {
					amt := ma.Asset(policy, assetName)
					qty := bigIntToUint64(amt)
					if qty == 0 {
						continue
					}
					key := pHex + ":" + string(assetName)
					distinctAssets[key] = struct{}{}
					if isCIP68NFTAssetName(assetName) {
						f.HasCIP68NFT = true
					}
					if existing, ok := assetTotals[key]; ok {
						existing.Quantity += qty
					} else {
						assetTotals[key] = &txAssetFact{
							PolicyHex: pHex,
							RawName:   assetName,
							Quantity:  qty,
						}
					}
				}
			}
		}
	}

	if mint := tx.AssetMint(); mint != nil {
		for _, policy := range mint.Policies() {
			pHex := policy.String()
			for _, assetName := range mint.Assets(policy) {
				amt := mint.Asset(policy, assetName)
				if amt == nil || amt.Sign() == 0 {
					continue
				}
				absAmt := new(big.Int).Abs(amt)
				qty := bigIntToUint64(absAmt)
				key := pHex + ":" + string(assetName)
				distinctAssets[key] = struct{}{}
				if isCIP68NFTAssetName(assetName) {
					f.HasCIP68NFT = true
				}
				if existing, ok := assetTotals[key]; ok {
					existing.IsMint = true
				} else {
					assetTotals[key] = &txAssetFact{
						PolicyHex: pHex,
						RawName:   assetName,
						Quantity:  qty,
						IsMint:    true,
					}
				}
			}
		}
	}

	for _, af := range assetTotals {
		f.Assets = append(f.Assets, *af)
	}
	sort.Slice(f.Assets, func(i, j int) bool {
		_, okI := lookupPolicy(f.Assets[i].PolicyHex)
		_, okJ := lookupPolicy(f.Assets[j].PolicyHex)
		if okI != okJ {
			return okI
		}
		if f.Assets[i].Quantity != f.Assets[j].Quantity {
			return f.Assets[i].Quantity > f.Assets[j].Quantity
		}
		return f.Assets[i].PolicyHex < f.Assets[j].PolicyHex
	})

	if w := tx.Witnesses(); w != nil {
		if len(w.PlutusV3Scripts()) > 0 {
			f.HasPlutusScript = true
			f.PlutusVersion = "V3"
		} else if len(w.PlutusV2Scripts()) > 0 {
			f.HasPlutusScript = true
			f.PlutusVersion = "V2"
		} else if len(w.PlutusV1Scripts()) > 0 {
			f.HasPlutusScript = true
			f.PlutusVersion = "V1"
		}
		if r := w.Redeemers(); r != nil {
			for range r.Iter() {
				f.HasRedeemers = true
				break
			}
		}
	}

	if len(tx.Certificates()) > 0 {
		f.HasStakingCerts = true
	}
	if len(tx.Withdrawals()) > 0 {
		f.HasWithdrawals = true
	}
	if len(tx.VotingProcedures()) > 0 || len(tx.ProposalProcedures()) > 0 {
		f.HasGovernance = true
	}

	if md := tx.Metadata(); md != nil && hasMetadataLabel(md, 721) {
		f.HasCIP25Metadata = true
	} else if aux := tx.AuxiliaryData(); aux != nil {
		if md, err := aux.Metadata(); err == nil && md != nil && hasMetadataLabel(md, 721) {
			f.HasCIP25Metadata = true
		}
	}

	return f
}

func hasMetadataLabel(md common.TransactionMetadatum, target int64) bool {
	mm, ok := md.(common.MetaMap)
	if !ok {
		if ptr, okPtr := md.(*common.MetaMap); okPtr && ptr != nil {
			mm = *ptr
		} else {
			return false
		}
	}
	for _, pair := range mm.Pairs {
		switch k := pair.Key.(type) {
		case common.MetaInt:
			if k.Value != nil && k.Value.IsInt64() && k.Value.Int64() == target {
				return true
			}
		case *common.MetaInt:
			if k != nil && k.Value != nil && k.Value.IsInt64() && k.Value.Int64() == target {
				return true
			}
		}
	}
	return false
}

// classifyTxFacts implements honest, deterministic local classification:
//  1. defi_dex:    known DEX policy OR Plutus script witnesses/redeemers
//  2. stablecoin:  curated stablecoin policy (USDM, DJED, iUSD, USDA) without DEX script
//  3. staking_gov: stake registration/delegation/withdrawal or Conway governance certs/votes/proposals
//  4. nft_cnft:    CIP-25 (721) metadata, CIP-68 NFT prefix, or qty-1 native asset mint/transfer
//  5. native_ada:  plain ADA or general native-token transfer
func classifyTxFacts(f txFacts) DecodedTx {
	var matchedDEX string
	var matchedStable string
	var matchedStableQty string
	hasQtyOneAsset := false
	hasAnyMint := false

	decodedAssets := make([]DecodedAsset, 0, min(len(f.Assets), blockFlowMaxAssetsTx))
	for _, a := range f.Assets {
		if a.IsMint {
			hasAnyMint = true
		}
		entry, known := lookupPolicy(a.PolicyHex)
		if known && entry.Category == "defi_dex" && matchedDEX == "" {
			matchedDEX = entry.Protocol
		}
		if known && entry.Category == "stablecoin" && matchedStable == "" {
			matchedStable = entry.Symbol
			matchedStableQty = formatTokenQty(a.Quantity, entry.Decimals)
		}
		if !known && a.Quantity == 1 {
			hasQtyOneAsset = true
		}
		if len(decodedAssets) < blockFlowMaxAssetsTx {
			qtyStr := formatWithCommas(a.Quantity)
			if known && entry.Decimals > 0 {
				qtyStr = formatTokenQty(a.Quantity, entry.Decimals)
			}
			decodedAssets = append(decodedAssets, DecodedAsset{
				Name:        decodeAssetDisplayName(a.PolicyHex, a.RawName),
				PolicyShort: shortPolicy(a.PolicyHex),
				Quantity:    qtyStr,
			})
		}
	}

	var cat string
	var summary string

	switch {
	case matchedDEX != "" || f.HasPlutusScript || f.HasRedeemers:
		cat = CatDeFiDEX
		prefix := "Plutus script tx"
		if matchedDEX != "" {
			prefix = matchedDEX + " swap / Plutus"
		} else if f.PlutusVersion != "" {
			prefix = "Plutus " + f.PlutusVersion + " script"
		}
		if matchedStable != "" {
			summary = fmt.Sprintf("%s · %s + %s %s", prefix, formatADA(f.Lovelace), matchedStableQty, matchedStable)
		} else if len(decodedAssets) > 0 {
			summary = fmt.Sprintf("%s · %s + %s %s", prefix, formatADA(f.Lovelace), decodedAssets[0].Quantity, decodedAssets[0].Name)
		} else {
			summary = fmt.Sprintf("%s · %s (%d outputs)", prefix, formatADA(f.Lovelace), f.OutputCount)
		}

	case matchedStable != "":
		cat = CatStablecoin
		verb := "Token bundle"
		if hasAnyMint {
			verb = "Stablecoin mint"
		}
		summary = fmt.Sprintf("%s · %s %s + %s min-UTxO", verb, matchedStableQty, matchedStable, formatADA(f.Lovelace))

	case f.HasGovernance || f.HasStakingCerts || f.HasWithdrawals:
		cat = CatStakingGov
		switch {
		case f.HasGovernance:
			summary = fmt.Sprintf("Conway governance · %s fee", formatADA(f.FeeLovelace))
		case f.HasWithdrawals:
			summary = fmt.Sprintf("Stake reward withdrawal · %s (%s fee)", formatADA(f.Lovelace), formatADA(f.FeeLovelace))
		default:
			summary = fmt.Sprintf("Stake delegation · %s fee", formatADA(f.FeeLovelace))
		}

	case f.HasCIP25Metadata || f.HasCIP68NFT || hasQtyOneAsset:
		cat = CatNFTCNFT
		kind := "CNFT transfer"
		if f.HasCIP68NFT && hasAnyMint {
			kind = "CIP-68 mint"
		} else if f.HasCIP68NFT {
			kind = "CIP-68 transfer"
		} else if f.HasCIP25Metadata && hasAnyMint {
			kind = "CIP-25 mint"
		} else if f.HasCIP25Metadata {
			kind = "CIP-25 CNFT"
		} else if hasAnyMint {
			kind = "NFT mint"
		}
		assetCount := max(len(f.Assets), 1)
		noun := "asset"
		if assetCount > 1 {
			noun = "assets"
		}
		summary = fmt.Sprintf("%s · %d %s + %s", kind, assetCount, noun, formatADA(f.Lovelace))

	default:
		cat = CatNativeADA
		if len(decodedAssets) > 0 {
			summary = fmt.Sprintf("Native token transfer · %s + %d asset(s)", formatADA(f.Lovelace), len(f.Assets))
		} else if f.OutputCount > 2 {
			summary = fmt.Sprintf("Multi-output transfer · %s (%d outputs)", formatADA(f.Lovelace), f.OutputCount)
		} else {
			summary = fmt.Sprintf("Payment · %s (%d outputs)", formatADA(f.Lovelace), max(f.OutputCount, 1))
		}
	}

	return DecodedTx{
		Hash:          f.Hash,
		ShortHash:     shortHash(f.Hash),
		Category:      cat,
		CategoryLabel: categoryInfo[cat].Label,
		Summary:       summary,
		Lovelace:      f.Lovelace,
		FeeLovelace:   f.FeeLovelace,
		OutputCount:   f.OutputCount,
		Assets:        decodedAssets,
	}
}

// seedDemoBlocks populates a deterministic 12-block window when
// IDEFY_BLOCKFLOW_DEMO=1 is set (off by default in production).
func (b *BlockFlowService) seedDemoBlocks(now time.Time) {
	type blkSpec struct {
		num      uint64
		slot     uint64
		ageSec   int64
		size     uint64
		txCount  int
		distinct int
		counts   map[string]int
		lovelace map[string]uint64
		txs      []DecodedTx
	}

	newestTxs := []DecodedTx{
		{
			Hash: "9f4a8e110c32b7a91c0d4e7f2b5a8c9d0e1f2a3b4c5d6e7f8a9b0c1d2e3f28c4", ShortHash: "9f4a…28c4",
			Category: CatDeFiDEX, CategoryLabel: "DeFi / DEX",
			Summary: "Minswap swap / Plutus · 14,200 ₳ + 8,940 USDM", Lovelace: 14_200_000_000, FeeLovelace: 410_000, OutputCount: 3,
			Assets: []DecodedAsset{{Name: "USDM", PolicyShort: "c48cbb…47ad", Quantity: "8,940"}},
		},
		{
			Hash: "7c1b3d220a88f1e45b6c7d8e9f0a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6ee0a9", ShortHash: "7c1b…e0a9",
			Category: CatStablecoin, CategoryLabel: "Stablecoin",
			Summary: "Token bundle · 12,500 DJED + 2.40 ₳ min-UTxO", Lovelace: 2_400_000, FeeLovelace: 195_000, OutputCount: 2,
			Assets: []DecodedAsset{{Name: "DJED", PolicyShort: "8db269…cd61", Quantity: "12,500"}},
		},
		{
			Hash: "3d829a441f77c2e34d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a0b1c2d3e4f5ab417", ShortHash: "3d82…b417",
			Category: CatNativeADA, CategoryLabel: "Native ADA",
			Summary: "Multi-output transfer · 245,000 ₳ (6 outputs)", Lovelace: 245_000_000_000, FeeLovelace: 215_000, OutputCount: 6,
			Assets: []DecodedAsset{},
		},
		{
			Hash: "f05e12ab34cd56ef78901234567890abcdef1234567890abcdef123456789d73", ShortHash: "f05e…9d73",
			Category: CatNFTCNFT, CategoryLabel: "NFT / CNFT",
			Summary: "CIP-68 mint · 1 asset + 3.10 ₳", Lovelace: 3_100_000, FeeLovelace: 280_000, OutputCount: 2,
			Assets: []DecodedAsset{{Name: "CNFT", PolicyShort: "a1b2c3…9f0e", Quantity: "1"}},
		},
		{
			Hash: "b6a177fe88dc99ba00112233445566778899aabbccddeeff0011223344554c08", ShortHash: "b6a1…4c08",
			Category: CatStakingGov, CategoryLabel: "Staking / Gov",
			Summary: "Conway governance · 0.19 ₳ fee", Lovelace: 190_000, FeeLovelace: 190_000, OutputCount: 1,
			Assets: []DecodedAsset{},
		},
		{
			Hash: "09de45fa67bc89de0123456789abcdef0123456789abcdef0123456789ab77f1", ShortHash: "09de…77f1",
			Category: CatNativeADA, CategoryLabel: "Native ADA",
			Summary: "Payment · 88,310 ₳ (2 outputs)", Lovelace: 88_310_000_000, FeeLovelace: 175_000, OutputCount: 2,
			Assets: []DecodedAsset{},
		},
	}

	specs := []blkSpec{
		{11842912, 142908311, 4, 58400, 34, 9, map[string]int{CatNativeADA: 15, CatStablecoin: 6, CatDeFiDEX: 8, CatNFTCNFT: 2, CatStakingGov: 3}, map[string]uint64{CatNativeADA: 333_310_000_000, CatDeFiDEX: 142_000_000_000, CatStablecoin: 68_000_000_000, CatStakingGov: 49_000_000_000, CatNFTCNFT: 5_200_000_000}, newestTxs},
		{11842911, 142908291, 24, 48900, 29, 7, map[string]int{CatNativeADA: 13, CatStablecoin: 5, CatDeFiDEX: 7, CatNFTCNFT: 2, CatStakingGov: 2}, map[string]uint64{CatNativeADA: 290_000_000_000, CatDeFiDEX: 118_000_000_000, CatStablecoin: 54_000_000_000, CatStakingGov: 42_000_000_000, CatNFTCNFT: 4_100_000_000}, newestTxs[:4]},
		{11842910, 142908272, 43, 63100, 38, 8, map[string]int{CatNativeADA: 17, CatStablecoin: 6, CatDeFiDEX: 9, CatNFTCNFT: 2, CatStakingGov: 4}, map[string]uint64{CatNativeADA: 365_000_000_000, CatDeFiDEX: 155_000_000_000, CatStablecoin: 62_000_000_000, CatStakingGov: 58_000_000_000, CatNFTCNFT: 6_000_000_000}, newestTxs[:5]},
		{11842909, 142908251, 64, 39200, 14, 5, map[string]int{CatNativeADA: 8, CatStablecoin: 3, CatDeFiDEX: 2, CatNFTCNFT: 0, CatStakingGov: 1}, map[string]uint64{CatNativeADA: 185_000_000_000, CatDeFiDEX: 64_000_000_000, CatStablecoin: 39_000_000_000, CatStakingGov: 26_000_000_000, CatNFTCNFT: 1_500_000_000}, newestTxs[:3]},
		{11842908, 142908230, 85, 52000, 31, 7, map[string]int{CatNativeADA: 14, CatStablecoin: 5, CatDeFiDEX: 7, CatNFTCNFT: 2, CatStakingGov: 3}, map[string]uint64{CatNativeADA: 248_000_000_000, CatDeFiDEX: 96_000_000_000, CatStablecoin: 48_000_000_000, CatStakingGov: 38_000_000_000, CatNFTCNFT: 4_500_000_000}, newestTxs[:5]},
		{11842907, 142908211, 104, 46500, 25, 6, map[string]int{CatNativeADA: 11, CatStablecoin: 3, CatDeFiDEX: 6, CatNFTCNFT: 2, CatStakingGov: 3}, map[string]uint64{CatNativeADA: 199_000_000_000, CatDeFiDEX: 65_000_000_000, CatStablecoin: 39_000_000_000, CatStakingGov: 32_000_000_000, CatNFTCNFT: 3_700_000_000}, newestTxs[:4]},
		{11842906, 142908192, 123, 55800, 32, 7, map[string]int{CatNativeADA: 14, CatStablecoin: 5, CatDeFiDEX: 8, CatNFTCNFT: 2, CatStakingGov: 3}, map[string]uint64{CatNativeADA: 270_000_000_000, CatDeFiDEX: 105_000_000_000, CatStablecoin: 51_000_000_000, CatStakingGov: 40_000_000_000, CatNFTCNFT: 3_800_000_000}, newestTxs[:3]},
		{11842905, 142908171, 144, 67200, 41, 10, map[string]int{CatNativeADA: 19, CatStablecoin: 7, CatDeFiDEX: 10, CatNFTCNFT: 2, CatStakingGov: 3}, map[string]uint64{CatNativeADA: 380_000_000_000, CatDeFiDEX: 148_000_000_000, CatStablecoin: 71_000_000_000, CatStakingGov: 44_000_000_000, CatNFTCNFT: 5_000_000_000}, newestTxs[:3]},
		{11842904, 142908153, 162, 31400, 16, 4, map[string]int{CatNativeADA: 8, CatStablecoin: 2, CatDeFiDEX: 4, CatNFTCNFT: 1, CatStakingGov: 1}, map[string]uint64{CatNativeADA: 142_000_000_000, CatDeFiDEX: 52_000_000_000, CatStablecoin: 25_000_000_000, CatStakingGov: 18_000_000_000, CatNFTCNFT: 2_100_000_000}, newestTxs[:2]},
		{11842903, 142908135, 180, 61900, 36, 8, map[string]int{CatNativeADA: 16, CatStablecoin: 6, CatDeFiDEX: 9, CatNFTCNFT: 2, CatStakingGov: 3}, map[string]uint64{CatNativeADA: 310_000_000_000, CatDeFiDEX: 122_000_000_000, CatStablecoin: 59_000_000_000, CatStakingGov: 37_000_000_000, CatNFTCNFT: 4_200_000_000}, newestTxs[:3]},
		{11842902, 142908116, 199, 49100, 27, 6, map[string]int{CatNativeADA: 12, CatStablecoin: 4, CatDeFiDEX: 6, CatNFTCNFT: 2, CatStakingGov: 3}, map[string]uint64{CatNativeADA: 225_000_000_000, CatDeFiDEX: 88_000_000_000, CatStablecoin: 44_000_000_000, CatStakingGov: 29_000_000_000, CatNFTCNFT: 3_100_000_000}, newestTxs[:2]},
		{11842901, 142908097, 218, 34200, 19, 5, map[string]int{CatNativeADA: 9, CatStablecoin: 3, CatDeFiDEX: 4, CatNFTCNFT: 1, CatStakingGov: 2}, map[string]uint64{CatNativeADA: 160_000_000_000, CatDeFiDEX: 61_000_000_000, CatStablecoin: 30_000_000_000, CatStakingGov: 21_000_000_000, CatNFTCNFT: 2_000_000_000}, newestTxs[:2]},
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.blocks = make([]SealedBlock, 0, len(specs))
	for _, sp := range specs {
		var totLov uint64
		for _, v := range sp.lovelace {
			totLov += v
		}
		b.blocks = append(b.blocks, SealedBlock{
			BlockNumber:      sp.num,
			Slot:             sp.slot,
			Hash:             fmt.Sprintf("%064x", sp.num),
			Era:              "Conway",
			SizeBytes:        sp.size,
			MaxBlockBytes:    cardanoMaxBlockBytes,
			SealedAt:         now.Unix() - sp.ageSec,
			TxCount:          sp.txCount,
			TotalLovelace:    totLov,
			DistinctAssets:   sp.distinct,
			CategoryCounts:   sp.counts,
			CategoryLovelace: sp.lovelace,
			Transactions:     sp.txs,
		})
	}
	mp := 2
	b.mempoolPending = &mp
	b.status = "live"
	b.updatedAt = now
}

func resolveNetworkMagic(networkName, rawMagic string) uint32 {
	if raw := strings.TrimSpace(rawMagic); raw != "" {
		var v uint64
		if _, err := fmt.Sscanf(raw, "%d", &v); err == nil && v > 0 && v <= math.MaxUint32 {
			return uint32(v)
		}
	}
	switch strings.ToLower(strings.TrimSpace(networkName)) {
	case "preprod":
		return defaultPreprodMagic
	case "preview":
		return defaultPreviewMagic
	default:
		return defaultMainnetMagic
	}
}

func resolveSocketPath() string {
	if p := strings.TrimSpace(os.Getenv("CARDANO_NODE_SOCKET_PATH")); p != "" {
		return p
	}
	if p := strings.TrimSpace(os.Getenv("CARDANO_SOCKET_PATH")); p != "" {
		return p
	}
	// docker-compose.yml mounts data/ipc to /node-ipc:ro; prefer it when present.
	if st, err := os.Stat("/node-ipc"); err == nil && st.IsDir() {
		return "/node-ipc/node.socket"
	}
	return "/ipc/node.socket"
}
