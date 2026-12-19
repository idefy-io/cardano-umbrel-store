# IDEFY Cardano Relay Node (Tier 2) — scaffold

Status: **scaffold only, not installable yet.** The dashboard image
`ghcr.io/idefy-io/cardano-relay-dashboard:0.1.0` is published and pinned by
digest, Mithril bootstrap is documented but not automated, and nothing here has
been run on an Umbrel. Nothing in this directory has been pushed.

This app is separate from the Tier 1 **Cardano Node** app (`idefy-cardano-dolos`,
Umbrel port 3201). The relay app uses Umbrel port **3202**.

## Architecture

```
umbrel app_proxy (port 3202, Umbrel login required)
        │
        ▼
dashboard  ── scrapes ──►  node: Prometheus http://node:12798/metrics
(relay-dashboard, Go,        (EKG node:12788 is only probed for reachability)
 Concept 4 UI, :3202)
                                  │
                                  ▼
                     node: Haskell cardano-node 11.2.4
                     ghcr.io/intersectmbo/cardano-node:11.2.4 (pinned by digest)
                     UTxO-HD InMemory ledger backend (V2InMemory)
                     P2P, outbound-only by default
```

| Service | Image | Limits | Storage |
| --- | --- | --- | --- |
| `node` | `ghcr.io/intersectmbo/cardano-node:11.2.4@sha256:66b99221…` | 10 GiB RAM, 2 CPU | `data/db`, `data/ipc`, `data/config`; seed `config/` read-only |
| `dashboard` | `ghcr.io/idefy-io/cardano-relay-dashboard:0.1.0@sha256:d2cbe2fb…` | 128 MiB RAM, 0.25 CPU | `data/ipc` and `data/config` read-only, `data/dashboard` writable |

There are **no API sidecars**: no Ogmios, no Kupo, no `cardano-submit-api`, and
no Blockfrost-compatible API.

### Startup flow

1. `hooks/pre-start` creates the data directories, copies the rendered
   `topology.preprod.json`, `topology.mainnet.json` and
   `config.lsm.overlay.json` into `config/`, and writes
   `config/relay-entrypoint.sh`.
2. The node container runs that script. It merges the overlay into the network
   config bundled in the 11.2.4 image, copies the matching genesis files and
   `peer-snapshot.json` next to it, selects the packaged topology, and then
   starts `cardano-node`.
3. The dashboard serves the UI on `:3202` behind the Umbrel proxy.

### Image verification (19 Dec 2026)

- `ghcr.io/intersectmbo/cardano-node:11.2.4` exists and is public. Its
  multi-arch index digest is
  `sha256:66b992215ca8d7249b6e5ec7e14a6cc038ce609521e80784d3e27eeb8cdae3f1`
  (linux/amd64 `sha256:08d8111f…`, linux/arm64 `sha256:9474b3dd…`).
- `ghcr.io/idefy-io/cardano-relay-dashboard:0.1.0` exists and is public. Its
  multi-arch index digest is
  `sha256:d2cbe2fb4e0f21e6f25d4ad1d916b0dbe5be70a7007d4e0f45df388fb5ed3150`
  (linux/amd64 + linux/arm64, from
  [publish run 50534143703](https://github.com/idefy-io/cardano-umbrel-store/actions/runs/50534143703)).
- `ghcr.io/idefy-io/cardano-relay-node` does not exist. No custom node image is
  needed, because the official image already ships bash, jq, and the network
  configs.
- The amd64 image layers were extracted and the binary reports
  `cardano-node 11.2.4`.

## Configuration: what 11.2.4 actually accepts

These were checked with `cardano-node config resolve` and
`cardano-node config schema` on the extracted 11.2.4 binary. Details are in
[`config/CONFIG-NOTES.txt`](config/CONFIG-NOTES.txt).

| Setting | Scaffold value | Note |
| --- | --- | --- |
| Ledger backend | `"Backend": "V2InMemory"` | Canonical 11.2.4 / cardano-config v2 string (image default). LSM `{ "LSM": {} }` uses `io_uring`, which Umbrel's Docker seccomp profile blocks. `"V1LSM"` is **rejected**. |
| Diffusion | `"DiffusionMode": "InitiatorOnly"` | Outbound-only. The default is `InitiatorAndResponder`. |
| Peer sharing | `"PeerSharing": false` | A boolean in 11.2.4. The resolved default is `true`. The strings `PeerSharingEnabled` / `PeerSharingDisabled` are not used. |
| Prometheus | `PrometheusSimple suffix 0.0.0.0 12798` | The image binds `127.0.0.1`, which the dashboard container cannot reach. Port 12798 stays on the internal network. |
| EKG | not configured | The 11.2.4 schema has no `hasEKG` key. See CONFIG-NOTES. |

The rendered overlay was resolved successfully for Preprod and Mainnet, both in
the default mode and in the opt-in inbound mode.

## Hardware

These figures come from the cardano-node 11.2.4 release notes' minimum system
requirements and from the approved Tier 2 scope. They are not measurements from
this scaffold.

| | Preprod (scaffold default) | Mainnet |
| --- | --- | --- |
| RAM | Lower than Mainnet; the 10 GiB container cap is shared | 16 GB recommended. Release notes list 8 GB minimum with the OnDisk backend (pending confirmation) and 24 GB with InMemory. |
| Disk | Smaller chain | 350 GB+ NVMe recommended. Release notes: 300 GB free, 350 GB recommended. |
| CPU | 2+ cores | x86 or ARM64, 2+ cores |

Raspberry Pi class devices are not a target for this relay app.

## Networking: outbound-only by default

By default the node only opens outbound connections
(`DiffusionMode: InitiatorOnly`), no host port is published, and peer sharing is
off. It still syncs and gossips over the connections it opens, and no router
changes are needed.

### Opt-in inbound TCP 3001

Only do this if you want other nodes to connect to yours.

1. Forward **TCP 3001** on your router to this Umbrel's LAN address.
2. In `docker-compose.yml`, add to the `node` service:
   ```yaml
   ports:
     - "3001:3001"
   ```
   and set:
   ```yaml
   environment:
     DIFFUSION_MODE: InitiatorAndResponder
     PEER_SHARING: "true"
   ```
3. Restart the app. The dashboard badge reads the `INBOUND_P2P` dashboard
   setting; set it to `enabled` as well so the badge matches. A settings UI is
   not part of this scaffold.

Home connections behind CGNAT cannot accept inbound peers even with forwarding.

## Mithril bootstrap

The 11.2.4 image does not include `mithril-client`. `hooks/pre-start`
documents the planned Mithril flow, but the scaffold does not download
snapshots. Until that is built, a fresh node syncs from genesis.

## Non-goals for this scaffold

- No API sidecars (Ogmios, Kupo, Submit API, Blockfrost RYO).
- No stake pool / block production and no signing keys.
- No network switcher UI (Preprod is fixed in compose).
- No push, publish, or Umbrel install.

## Build the dashboard

```bash
cd relay-dashboard
CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /tmp/relay-dash .
```

The publish workflow is
[`.github/workflows/publish-relay-dashboard.yml`](../.github/workflows/publish-relay-dashboard.yml).
`docker-compose.yml` pins the verified `0.1.0` multi-arch index
(`linux/amd64` + `linux/arm64`):
`ghcr.io/idefy-io/cardano-relay-dashboard:0.1.0@sha256:d2cbe2fb4e0f21e6f25d4ad1d916b0dbe5be70a7007d4e0f45df388fb5ed3150`.
After a later dashboard rebuild, copy the new digest from the job summary
(`steps.build.outputs.digest`) and update that pin.
