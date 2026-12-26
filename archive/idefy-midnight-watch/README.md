# IDEFY Midnight Network Watch (`idefy-midnight-watch`)

Status: **Archived** 26 December 2026. Not listed in the IDEFY Umbrel store.
See [`ARCHIVED.md`](ARCHIVED.md) and [`../README.md`](../README.md).

Midnight Network Watch lets you watch live activity on the Midnight Network from your home Umbrel box. It works out of the box on Midnight Preview (the practice network). To watch Preprod (the dress rehearsal) or Mainnet (the real network), add a free Blockfrost key in Network Settings. It watches the network from outside; it does not run a Midnight node on your Umbrel.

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
