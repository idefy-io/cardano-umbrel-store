# IDEFY Cardano Relay Node

Status: **Live and installable** on UmbrelOS via the [IDEFY Cardano Umbrel Community App Store](../README.md) (manifest `11.2.4-3`, dashboard `v0.1.2` in this release).

This app runs the official Haskell `cardano-node` (`11.2.4`) as a standalone P2P Cardano Relay Node on Umbrel port **3202** with a Concept 4 operational dashboard (`Sovereign Earth` globe + `P2P Orbit` radar, live Prometheus + kernel TCP socket RTT metrics, 100% offline GeoIP, and an in-app Inbound P2P Settings toggle).

## Architecture

```
umbrel app_proxy (port 3202, Umbrel login required)
        │
        ▼
dashboard  ── scrapes ──►  node: Prometheus http://node:12798/metrics
(relay-dashboard, Go,        + /dashboard-data/peers-snapshot.json (ss -ti)
 Concept 4 UI, :3202)
                                  │
                                  ▼
                     node: Haskell cardano-node 11.2.4
                     ghcr.io/intersectmbo/cardano-node:11.2.4 (pinned by digest)
                     UTxO-HD V2InMemory ledger backend
                     Ouroboros P2P (outbound-only by default; opt-in inbound via Settings)
```

| Service | Image | Limits | Storage |
| --- | --- | --- | --- |
| `node` | `ghcr.io/intersectmbo/cardano-node:11.2.4` (digest-pinned in `docker-compose.yml`) | 10 GiB RAM, 2 CPU | `data/db`, `data/ipc`, `data/config`, `data/dashboard` |
| `dashboard` | `ghcr.io/idefy-io/cardano-relay-dashboard` (digest-pinned in `docker-compose.yml`) | 128 MiB RAM, 0.25 CPU | `data/ipc` and `data/config` read-only, `data/dashboard` writable |

There are **no API sidecars**: no Ogmios, no Kupo, no `cardano-submit-api`, and no Blockfrost-compatible API.

### Startup flow

1. `hooks/pre-start` creates the data directories, copies the rendered `topology.preprod.json`, `topology.mainnet.json`, and `config.lsm.overlay.json` into `config/`, and writes `config/relay-entrypoint.sh`.
2. `relay-entrypoint.sh` merges the overlay into the network config bundled in the 11.2.4 image, starts a 5-second kernel TCP socket/RTT collector (`ss -tinH` -> `/dashboard-data/peers-snapshot.json`), and supervises `cardano-node` with graceful `SIGTERM` reloads when Inbound P2P settings change (no Docker socket required).
3. The Go dashboard serves the UI on `:3202` behind the Umbrel proxy with zero external CDN or GeoIP API calls.

## Configuration: `cardano-node` 11.2.4

Verified with `cardano-node config resolve` and `cardano-node config schema` on the 11.2.4 binary. Details are in [`config/CONFIG-NOTES.txt`](config/CONFIG-NOTES.txt).

| Setting | Default | Note |
| --- | --- | --- |
| Ledger backend | `"Backend": "V2InMemory"` | Canonical 11.2.4 / cardano-config v2 string (image default). LSM `{ "LSM": {} }` requires `io_uring`, which Umbrel's Docker seccomp profile blocks. |
| Diffusion | `"DiffusionMode": "InitiatorOnly"` | Outbound-only by default. Toggling Inbound P2P ON in Settings switches to `InitiatorAndResponder`. |
| Peer sharing | `"PeerSharing": false` | Boolean in 11.2.4. Switches to `true` when Inbound P2P is enabled in Settings. |
| Prometheus | `PrometheusSimple suffix 0.0.0.0 12798` | Bound on the internal container network for the dashboard scraper. |

## Hardware

From the `cardano-node` 11.2.4 release notes and Tier 2 relay requirements:

| | Preprod (default) | Mainnet |
| --- | --- | --- |
| RAM | Lower than Mainnet; 10 GiB container cap | 16–24 GB recommended with `V2InMemory` |
| Disk | Smaller chain | 350 GB+ NVMe recommended |
| CPU | 2+ cores | x86_64 or ARM64, 2+ cores |

Raspberry Pi class devices are not a target for this relay app.

## Networking & Opt-In Inbound P2P (TCP 3001)

By default the node only opens outbound connections (`DiffusionMode: InitiatorOnly`, `PeerSharing: false`). No router changes are needed for outbound-only operation.

To accept inbound Cardano P2P peers:

1. Open **Settings** in the Cardano Relay Node dashboard (`:3202`) and toggle **Inbound P2P (TCP 3001)** ON, then click **Save & Apply**. The node wrapper automatically regenerates `config.json` (`InitiatorAndResponder` + `PeerSharing: true`) and gracefully reloads `cardano-node` — no manual `docker-compose.yml` edits required.
2. Forward external **TCP 3001** (or `30001`) on your router to `<umbrel-ip>:30001`. (`docker-compose.yml` maps host port `30001:3001/tcp` to avoid colliding with Umbrel's Ride The Lightning app on port `3001`.)

Home connections behind CGNAT cannot accept inbound peers even with port forwarding.

## Non-goals

- No API sidecars (Ogmios, Kupo, Submit API, Blockfrost RYO).
- No stake pool / block production and no signing keys.

## Build & Test the Dashboard

```bash
cd idefy-cardano-relay/relay-dashboard
CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /tmp/relay-dash .
bash smoke-test.sh
```

The multi-arch GHCR publish workflow is [`.github/workflows/publish-relay-dashboard.yml`](../.github/workflows/publish-relay-dashboard.yml). After a dashboard release builds on `main`, pin the published multi-arch digest in `docker-compose.yml` and bump `version` in `umbrel-app.yml`.
