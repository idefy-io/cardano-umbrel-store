package main

import (
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Curated Cardano Mainnet policy IDs used for honest local transaction
// classification. All IDs are 28-byte (56-hex) Blake2b-224 policy hashes
// verified against public Cardano explorers (Cardanoscan / AdaStat) and
// official protocol announcements. Zero external API calls are made at runtime.

type registryEntry struct {
	Symbol   string
	Protocol string
	Category string // "stablecoin" or "defi_dex"
	Decimals int
}

var curatedPolicies = map[string]registryEntry{
	// Verified Cardano Mainnet Stablecoins
	// USDM (Mehen / Moneta): verified via AdaStat & official Mehen policy
	"c48cbb3d5e57ed56e276bc45f99ab39abe94e6cd7ac39fb402da47ad": {Symbol: "USDM", Protocol: "Mehen USDM", Category: "stablecoin", Decimals: 6},
	// DJED (COTI / IOG): verified via Cardanoscan & COTI Djed mainnet deployment
	"8db269c3ec630e06ae29f74bc39edd1f87c819f1056206e879a1cd61": {Symbol: "DJED", Protocol: "Djed", Category: "stablecoin", Decimals: 6},
	// iUSD (Indigo Protocol): verified via Indigo Protocol mainnet deployment
	"f66d78b4a3cb3d37afa0ec36461e51ecbde00f26c8f0a68f94b69880": {Symbol: "iUSD", Protocol: "Indigo iUSD", Category: "stablecoin", Decimals: 6},
	// USDA (Anzens): verified via official Anzens mainnet policy announcement
	"fe7c786ab321f41c654ef6c1af7b3250a613c24e4213e0425a7ae456": {Symbol: "USDA", Protocol: "Anzens USDA", Category: "stablecoin", Decimals: 6},

	// Verified Cardano Mainnet DeFi / DEX Protocols
	// Minswap MIN token & V2 LP/Pool NFT policy: verified via AdaStat / Cardanoscan
	"29d222ce763455e3d7a09a665ce554f00ac89d2e99a1a83d267170c6": {Symbol: "MIN", Protocol: "Minswap", Category: "defi_dex", Decimals: 6},
	"f5808c2c990d86da54bfc97d89cee6efa20cd8461616359478d96b4c": {Symbol: "MIN-LP", Protocol: "Minswap", Category: "defi_dex", Decimals: 0},
	// SundaeSwap SUNDAE token: verified via Sundae Labs mainnet deployment
	"9a9693a9a37912a5097918f97918d15240c92ab729a0b7c4aa144d77": {Symbol: "SUNDAE", Protocol: "SundaeSwap", Category: "defi_dex", Decimals: 6},
	// WingRiders WRT governance token: verified via AdaStat
	"c0ee29a85b13209423b10447d3c2e6a50641a15c57770e27cb9d5073": {Symbol: "WRT", Protocol: "WingRiders", Category: "defi_dex", Decimals: 6},
	// Splash SPLASH token: verified via AdaStat
	"ececc92aeaaac1f5b665f567b01baec8bc2771804b4c21716a87a4e3": {Symbol: "SPLASH", Protocol: "Splash", Category: "defi_dex", Decimals: 6},
	// Liqwid Finance LQ token: verified via Liqwid Labs docs
	"da8c30857834c6ae7203935b89278c532b3995245295456f993e1d24": {Symbol: "LQ", Protocol: "Liqwid", Category: "defi_dex", Decimals: 6},
	// Indigo DAO INDY token: verified via AdaStat
	"533bb94a8850ee3ccbe483106489399112b74c905342cb1792a797a0": {Symbol: "INDY", Protocol: "Indigo", Category: "defi_dex", Decimals: 6},
}

// CIP-68 4-byte asset name label prefixes.
var (
	cip68RefNFTPrefix = []byte{0x00, 0x06, 0x43, 0xb0} // (100) Reference NFT
	cip68UserNFTPrefix = []byte{0x00, 0x0d, 0xe1, 0x40} // (222) User NFT
	cip68FTPrefix      = []byte{0x00, 0x14, 0xdf, 0x10} // (333) Fungible Token
	cip68RFTPrefix     = []byte{0x00, 0x1b, 0xc2, 0x80} // (444) Rich Fungible Token
)

func hasPrefixBytes(b, prefix []byte) bool {
	if len(b) < len(prefix) {
		return false
	}
	for i := range prefix {
		if b[i] != prefix[i] {
			return false
		}
	}
	return true
}

func isCIP68NFTAssetName(raw []byte) bool {
	return hasPrefixBytes(raw, cip68RefNFTPrefix) ||
		hasPrefixBytes(raw, cip68UserNFTPrefix) ||
		hasPrefixBytes(raw, cip68RFTPrefix)
}

func isCIP68FTAssetName(raw []byte) bool {
	return hasPrefixBytes(raw, cip68FTPrefix)
}

func lookupPolicy(policyHex string) (registryEntry, bool) {
	e, ok := curatedPolicies[strings.ToLower(strings.TrimSpace(policyHex))]
	return e, ok
}

// decodeAssetDisplayName returns a clean human-readable asset name from raw
// Cardano asset name bytes, stripping CIP-68 4-byte prefixes when present.
func decodeAssetDisplayName(policyHex string, raw []byte) string {
	if entry, ok := lookupPolicy(policyHex); ok && entry.Symbol != "" {
		// For curated stablecoins / fungible governance tokens, prefer the clean symbol.
		if entry.Category == "stablecoin" || len(raw) == 0 {
			return entry.Symbol
		}
	}
	payload := raw
	if isCIP68NFTAssetName(raw) || isCIP68FTAssetName(raw) {
		payload = raw[4:]
	}
	if len(payload) == 0 {
		if entry, ok := lookupPolicy(policyHex); ok && entry.Symbol != "" {
			return entry.Symbol
		}
		return shortPolicy(policyHex)
	}
	if isPrintableUTF8(payload) {
		s := strings.TrimSpace(string(payload))
		if len(s) > 24 {
			s = s[:24] + "…"
		}
		return s
	}
	hx := hex.EncodeToString(payload)
	if len(hx) > 12 {
		return hx[:12] + "…"
	}
	return hx
}

func isPrintableUTF8(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	for _, r := range string(b) {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func shortPolicy(policyHex string) string {
	p := strings.ToLower(strings.TrimSpace(policyHex))
	if len(p) <= 10 {
		return p
	}
	return p[:6] + "…" + p[len(p)-4:]
}

func shortHash(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	if len(h) <= 12 {
		return h
	}
	return h[:4] + "…" + h[len(h)-4:]
}

func formatADA(lovelace uint64) string {
	ada := float64(lovelace) / 1_000_000.0
	switch {
	case ada >= 1_000_000:
		return fmt.Sprintf("%.2fM ₳", ada/1_000_000.0)
	case ada >= 10_000:
		return fmt.Sprintf("%s ₳", formatWithCommas(uint64(ada+0.5)))
	case ada >= 100:
		return fmt.Sprintf("%s ₳", formatWithCommas(uint64(ada+0.5)))
	default:
		return fmt.Sprintf("%.2f ₳", ada)
	}
}

func formatWithCommas(n uint64) string {
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
		if len(s) > rem {
			b.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		b.WriteString(s[i : i+3])
		if i+3 < len(s) {
			b.WriteByte(',')
		}
	}
	return b.String()
}

func formatTokenQty(raw uint64, decimals int) string {
	if decimals <= 0 {
		return formatWithCommas(raw)
	}
	div := uint64(1)
	for i := 0; i < decimals; i++ {
		div *= 10
	}
	whole := raw / div
	if whole >= 1000 {
		return formatWithCommas(whole)
	}
	frac := raw % div
	if frac == 0 {
		return formatWithCommas(whole)
	}
	// Trim trailing zeroes to at most 2 decimal places
	f := float64(raw) / float64(div)
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", f), "0"), ".")
}
