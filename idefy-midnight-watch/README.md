# IDEFY Midnight Network Watch (`idefy-midnight-watch`)

A lightweight (**128 MiB RAM cap**, zero local chain storage) Umbrel Community App Store tile that monitors live **Midnight Network** activity via remote Substrate RPC.

> **Honest Scope:** This app is a **network monitor fed by remote RPC** — it is **NOT** a local Midnight relay, validator, or full node. A full Midnight node currently requires 32 GB+ RAM plus a Cardano `cardano-node`, `db-sync`, and PostgreSQL follower, which does not fit on 16 GB mini-PCs.

## Features
- **Live Block & Finality Frontier:** Real-time WebSocket streaming (`chain_subscribeNewHeads` + `chain_subscribeFinalizedHeads`) with automatic HTTP polling fallback, tracking the rolling 24-block ring and visually separating unfinalized `BEST` heads from GRANDPA `FINALIZED` blocks.
- **Block Inspector:** Click any block to inspect block/parent hashes, state & extrinsics roots, Aura slot, decoded SCALE `Timestamp::set` on-chain timestamp, and extrinsic summaries.
- **Federated vs. Registered Producer Seats:** Live on-chain Ariadne D-Parameter (`systemParameters_getDParameter`, `systemParameters_getAriadneParameters`) and active epoch committee (`sidechain_getEpochCommittee`).
- **Network & RPC Settings:**
  - **Midnight Preview (Default · Free · No API Key):** `wss://rpc.preview.midnight.network`
  - **Midnight Mainnet (Blockfrost / Custom RPC):** `wss://rpc.midnight-mainnet.blockfrost.io` (supply a Blockfrost Midnight project token or custom node URL; Midnight retired unauthenticated Mainnet RPC in Nov 2026)
  - **Midnight Preprod (Blockfrost / Custom RPC):** `wss://rpc.midnight-preprod.blockfrost.io`
  - **Custom Local Node RPC:** Point directly at a self-hosted Tier 2 Midnight node (e.g. `ws://192.168.1.50:9944`).

Saved Blockfrost tokens are stored locally at `/data/settings.json` with `0600` permissions and are always masked in `GET /api/settings`.
