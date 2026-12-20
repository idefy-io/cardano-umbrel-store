package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcError       `json:"error"`
}

type RPCClient struct {
	httpURL string
	token   string
	client  *http.Client
}

func NewRPCClient(httpURL, token string) *RPCClient {
	return &RPCClient{
		httpURL: httpURL,
		token:   strings.TrimSpace(token),
		client: &http.Client{
			Timeout: 12 * time.Second,
		},
	}
}

func (c *RPCClient) Call(ctx context.Context, method string, params any, out any) (int64, error) {
	if c.httpURL == "" {
		return 0, errors.New("RPC HTTP endpoint is not configured")
	}
	if params == nil {
		params = []any{}
	}
	bodyBytes, err := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.httpURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "idefy-midnight-watch/0.1.0")
	if c.token != "" {
		req.Header.Set("project_id", c.token)
	}

	start := time.Now()
	resp, err := c.client.Do(req)
	rttMs := time.Since(start).Milliseconds()
	if err != nil {
		return rttMs, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return rttMs, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return rttMs, fmt.Errorf("HTTP %d: authentication required (check Blockfrost project token)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 160 {
			msg = msg[:160]
		}
		return rttMs, fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
	}

	var rpcResp rpcResponse
	if err := json.Unmarshal(raw, &rpcResp); err != nil {
		return rttMs, fmt.Errorf("invalid JSON-RPC response: %w", err)
	}
	if rpcResp.Error != nil {
		return rttMs, fmt.Errorf("RPC error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}
	if out != nil && len(rpcResp.Result) > 0 {
		if err := json.Unmarshal(rpcResp.Result, out); err != nil {
			return rttMs, fmt.Errorf("decode %s result: %w", method, err)
		}
	}
	return rttMs, nil
}

// Substrate RPC response structs.
type SubstrateHeader struct {
	ParentHash     string `json:"parentHash"`
	Number         string `json:"number"`
	StateRoot      string `json:"stateRoot"`
	ExtrinsicsRoot string `json:"extrinsicsRoot"`
	Digest         struct {
		Logs []string `json:"logs"`
	} `json:"digest"`
}

type SubstrateSignedBlock struct {
	Block struct {
		Header     SubstrateHeader `json:"header"`
		Extrinsics []string        `json:"extrinsics"`
	} `json:"block"`
}

type SystemHealth struct {
	Peers           int  `json:"peers"`
	IsSyncing       bool `json:"isSyncing"`
	ShouldHavePeers bool `json:"shouldHavePeers"`
}

type RuntimeVersion struct {
	SpecName           string `json:"specName"`
	ImplName           string `json:"implName"`
	SpecVersion        uint64 `json:"specVersion"`
	ImplVersion        uint64 `json:"implVersion"`
	TransactionVersion uint64 `json:"transactionVersion"`
}

type SidechainStatus struct {
	Sidechain struct {
		Epoch              uint64 `json:"epoch"`
		Slot               uint64 `json:"slot"`
		NextEpochTimestamp int64  `json:"nextEpochTimestamp"`
	} `json:"sidechain"`
	Mainchain struct {
		Epoch              uint64 `json:"epoch"`
		Slot               uint64 `json:"slot"`
		NextEpochTimestamp int64  `json:"nextEpochTimestamp"`
	} `json:"mainchain"`
}

type DParameter struct {
	NumPermissionedCandidates uint64 `json:"numPermissionedCandidates"`
	NumRegisteredCandidates   uint64 `json:"numRegisteredCandidates"`
}

type EpochCommitteeResponse struct {
	SidechainEpoch uint64 `json:"sidechainEpoch"`
	Committee      []struct {
		SidechainPubKey string `json:"sidechainPubKey"`
	} `json:"committee"`
}

type AriadnePermissionedCandidate struct {
	SidechainPublicKey string            `json:"sidechainPublicKey"`
	Keys               map[string]string `json:"keys"`
	IsValid            bool              `json:"isValid"`
}

type AriadneParametersResponse struct {
	DParameter             DParameter                     `json:"dParameter"`
	PermissionedCandidates []AriadnePermissionedCandidate `json:"permissionedCandidates"`
	CandidateRegistrations map[string]json.RawMessage     `json:"candidateRegistrations"`
}

func parseHexUint64(h string) (uint64, error) {
	s := strings.TrimPrefix(strings.TrimSpace(h), "0x")
	if s == "" {
		return 0, nil
	}
	return strconv.ParseUint(s, 16, 64)
}

// decodeCompactUint decodes a SCALE compact-encoded unsigned integer.
// Returns the decoded value, bytes consumed, and ok.
func decodeCompactUint(b []byte) (uint64, int, bool) {
	if len(b) == 0 {
		return 0, 0, false
	}
	mode := b[0] & 0x03
	switch mode {
	case 0:
		return uint64(b[0] >> 2), 1, true
	case 1:
		if len(b) < 2 {
			return 0, 0, false
		}
		v := uint64(binary.LittleEndian.Uint16(b[:2])) >> 2
		return v, 2, true
	case 2:
		if len(b) < 4 {
			return 0, 0, false
		}
		v := uint64(binary.LittleEndian.Uint32(b[:4])) >> 2
		return v, 4, true
	case 3:
		n := int(b[0]>>2) + 4
		if n > 8 || len(b) < 1+n {
			return 0, 0, false
		}
		var v uint64
		for i := 0; i < n; i++ {
			v |= uint64(b[1+i]) << (8 * i)
		}
		return v, 1 + n, true
	default:
		return 0, 0, false
	}
}

// extractAuraSlot parses the Substrate Aura PreRuntime digest log:
// 0x06 (PreRuntime) + 4-byte engine "aura" (0x61757261) + compact len (8) + uint64 LE slot.
func extractAuraSlot(logs []string) (uint64, bool) {
	for _, entry := range logs {
		raw, err := hex.DecodeString(strings.TrimPrefix(entry, "0x"))
		if err != nil || len(raw) < 14 {
			continue
		}
		if raw[0] != 0x06 {
			continue
		}
		if string(raw[1:5]) != "aura" {
			continue
		}
		payloadLen, consumed, ok := decodeCompactUint(raw[5:])
		if !ok || payloadLen != 8 || len(raw) < 5+consumed+8 {
			continue
		}
		slot := binary.LittleEndian.Uint64(raw[5+consumed : 5+consumed+8])
		return slot, true
	}
	return 0, false
}

// extractTimestampMs scans block extrinsics for the Substrate Timestamp::set inherent.
// On Midnight (Substrate extrinsic v4 or v5 bare):
// <compact-len> <version 0x04|0x05> <pallet 0x01|0x03> <call 0x00> <compact-uint64 ms>
func extractTimestampMs(extrinsics []string) (int64, bool) {
	for _, extHex := range extrinsics {
		raw, err := hex.DecodeString(strings.TrimPrefix(extHex, "0x"))
		if err != nil || len(raw) < 10 {
			continue
		}
		_, n, ok := decodeCompactUint(raw)
		if !ok || n >= len(raw) {
			continue
		}
		body := raw[n:]
		// Bare/unsigned extrinsic version is 0x04 or 0x05 (bit 7 = 0).
		if len(body) < 8 || (body[0]&0x80) != 0 {
			continue
		}
		// Timestamp::set is call index 0x00, typically pallet 0x01 (Midnight) or 0x03 (standard Substrate).
		if body[2] != 0x00 || (body[1] != 0x01 && body[1] != 0x03) {
			continue
		}
		ts, used, ok := decodeCompactUint(body[3:])
		if !ok || 3+used != len(body) {
			continue
		}
		// Sanity range: between 2024-01-01 and 2040-01-01 in Unix ms.
		if ts >= 1704067200000 && ts <= 2208988800000 {
			return int64(ts), true
		}
	}
	return 0, false
}

type ExtrinsicSummary struct {
	Index      int    `json:"index"`
	Kind       string `json:"kind"`
	SizeBytes  int    `json:"sizeBytes"`
	HexPreview string `json:"hexPreview"`
	Detail     string `json:"detail,omitempty"`
}

func summarizeExtrinsics(extrinsics []string) []ExtrinsicSummary {
	out := make([]ExtrinsicSummary, 0, len(extrinsics))
	for i, extHex := range extrinsics {
		clean := strings.TrimPrefix(extHex, "0x")
		raw, err := hex.DecodeString(clean)
		size := len(raw)
		preview := extHex
		if len(preview) > 34 {
			preview = preview[:34] + "…"
		}
		kind := "Extrinsic"
		detail := ""
		if err == nil && len(raw) >= 4 {
			if _, n, ok := decodeCompactUint(raw); ok && n < len(raw) {
				body := raw[n:]
				if len(body) >= 3 && (body[0]&0x80) != 0 {
					kind = "Signed Extrinsic"
				} else if len(body) >= 3 {
					if body[2] == 0x00 && (body[1] == 0x01 || body[1] == 0x03) {
						if ts, used, ok := decodeCompactUint(body[3:]); ok && 3+used == len(body) && ts >= 1704067200000 && ts <= 2208988800000 {
							kind = "Timestamp::set"
							detail = time.UnixMilli(int64(ts)).UTC().Format(time.RFC3339)
						} else {
							kind = "Inherent / Bare"
						}
					} else {
						kind = fmt.Sprintf("Inherent / Bare (pallet %d, call %d)", body[1], body[2])
					}
				}
			}
		}
		out = append(out, ExtrinsicSummary{
			Index:      i,
			Kind:       kind,
			SizeBytes:  size,
			HexPreview: preview,
			Detail:     detail,
		})
	}
	return out
}
