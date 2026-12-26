# IDEFY Cardano Node Relay

Status: **Installable** from the [IDEFY Cardano Umbrel Community App Store](../README.md). Store id stays `idefy-amaru-relay`. The dashboard image is published and digest-pinned.

This app runs [PRAGMA Amaru](https://github.com/pragma-org/amaru) (`v10.11.20261224`, `10.11.20261224^beta`) as a **Mainnet-first** P2P Cardano Node Relay on Umbrel port **3204**. **Powered by Amaru (Rust).** Typical RAM is about **2 GiB**.

## Architecture

```
umbrel app_proxy (port 3204, Umbrel login required)
        │ APP_HOST=idefy-amaru-relay_node_1  APP_PORT=3204
        ▼
node network namespace (dashboard uses network_mode: service:node)
  dashboard :3204 ── NETLINK_SOCK_DIAG (kernel TCP RTT, live sockets)
                  ── TCP probe 127.0.0.1:3001
                  ── reads /amaru-data/.idefy-node-info.json
                             /amaru-data/.idefy-bootstrap.log
                             /amaru-data/logs/amaru.ndjson
                             /amaru-data/peers-snapshot.json (fallback)
  node: Amaru v10.11.20261224
        ghcr.io/pragma-org/amaru (digest-pinned)
        first boot: `amaru node bootstrap` (Mithril-derived snapshots)
        then:         `amaru node run --network=mainnet`
        P2P listen 0.0.0.0:3001  (host 30002 only; 3204 is not published)
```

| Service | Image | Limits | Storage |
| --- | --- | --- | --- |
| `node` | `ghcr.io/pragma-org/amaru:v10.11.20261224` (digest-pinned in `docker-compose.yml`) | 3 GiB RAM, 1.5 CPU | `data/amaru` → `/var/lib/amaru` |
| `dashboard` | `ghcr.io/idefy-io/amaru-dashboard:0.4.2` (tag-only until the follow-up digest pin) | 128 MiB RAM, 0.25 CPU | `data/amaru` read-only + `data/dashboard` |

There are **no API sidecars**: no Ogmios, no Kupo, no submit API, no Blockfrost. Amaru's HTTP submit API stays off (`AMARU_SUBMIT_API_LISTEN_ON` unset).

### Data layout (survives image upgrades)

All chain state is on the Umbrel volume `${APP_DATA_DIR}/data/amaru`, not in the container image:

```
data/amaru/
  chain.mainnet.db/             RocksDB chain store
  ledger.mainnet.db/            RocksDB ledger store
  snapshots/                    Mithril-derived snapshot cache
  logs/amaru.ndjson             JSON traces for the dashboard (`AMARU_LOG_EXPORT`)
  peers-snapshot.json           live kernel TCP peers (globe / P2P Orbit)
  .idefy-bootstrap-complete     written only after a successful first bootstrap
  .idefy-bootstrap.log          first-boot bootstrap capture
  .idefy-node-info.json         network + binary/image identity
  .idefy-run-ready              present while `amaru node run` is the PID 1 command
```

Preprod (if you switch `AMARU_NETWORK`) uses `chain.preprod.db` and `ledger.preprod.db` next to the Mainnet folders. Switching networks does **not** wipe Mainnet data.

### Startup flow

1. `hooks/pre-start` creates `data/amaru` and `data/dashboard`, then writes `config/amaru-entrypoint.sh`.
2. The entrypoint:
   - **Empty chain/ledger:** runs `amaru node bootstrap --network=$AMARU_NETWORK` (Mithril-derived snapshots from Amaru's snapshot bucket), then writes `.idefy-bootstrap-complete`.
   - **Complete stores already on disk:** skips bootstrap, even if the Amaru image tag changed.
   - **Partial dirs (no RocksDB `CURRENT`):** deletes only the incomplete chain/ledger dirs (keeps `snapshots/`) and bootstraps again.
3. `exec amaru node run --network=$AMARU_NETWORK --tui=false`, with a 5s kernel TCP collector writing `peers-snapshot.json` (ss if present, else `/proc/net/tcp`).
4. The Go dashboard shares the node's network namespace (`network_mode: service:node`) and serves the UI on `:3204` behind the Umbrel proxy (`APP_HOST` is the node container). Sovereign Earth and P2P Orbit plot **live** remote peer IPs from `NETLINK_SOCK_DIAG` (kernel `tcpi_rtt`) when that dump sees sockets, falling back to `peers-snapshot.json` and Amaru `manager.peer.connect` log lines. Direction still comes from `handshake_completed` role. It never invents a tip, peer IP, RTT, or RAM figure. Host publish is only `30002:3001/tcp`.

Amaru does not expose a native Prometheus HTTP port. Metrics go out over OpenTelemetry/OTLP when `AMARU_LOG_OTLP` is set (off here, to avoid a collector sidecar on a 16 GB Umbrel). The dashboard therefore tails JSON logs.

## Ports

| What | Where | Notes |
| --- | --- | --- |
| Dashboard (Umbrel UI) | host / app **3204** | Behind Umbrel login via `app_proxy` |
| Cardano P2P (node-to-node) | host **30002** → container **3001** | Default Amaru listen address `0.0.0.0:3001`. Host 3001 is Ride The Lightning; host 30001 is archived `idefy-cardano-relay` |
| Submit API | off | Set `AMARU_SUBMIT_API_LISTEN_ON` only if you know you need it |
| Node-to-Client `node.socket` | not shipped | Future Amaru work; the dashboard says so plainly |

To accept inbound P2P from the internet, forward external TCP 3001 (or 30002) on your router to `<umbrel-ip>:30002`. Home connections behind CGNAT cannot accept inbound peers.

## Hardware

From the Amaru `v10.11.20261224` release notes and user guide:

| | Mainnet (default) | Preprod |
| --- | --- | --- |
| RAM | ~1 GiB RSS typical, 2 GiB recommended; container cap 3 GiB | Same cap |
| Disk | ~20–30 GB to start (snapshot bootstrap, not full history) | ~10 GB |
| CPU | 2+ cores, x86_64 or ARM64 | 2+ cores |

Raspberry Pi class devices are not a target. A 16 GB Umbrel that already runs Bitcoin Core + Bassin + Electrs is the sizing this cap is aimed at.

## Switching to Preprod

Mainnet is the default. Preprod is a public **test** network.

1. Stop the app.
2. In `docker-compose.yml`, set `AMARU_NETWORK: preprod` on `node` and `CARDANO_NETWORK: preprod` on `dashboard`.
3. Start the app. Amaru will bootstrap `chain.preprod.db` / `ledger.preprod.db` if they are empty.
4. The dashboard shows the same amber **Preprod Testnet — Not Mainnet** safety banner as the Haskell relay, and will not look like Mainnet.

Do not point both networks at the same db folders.

## Updating Amaru (weekly betas)

Amaru publishes a calendar beta about once a week (for example `v10.11.20261224`). This repo pins the **multi-arch manifest digest**, not `:latest` (`:latest` is Amaru's nightly).

One-click path:

1. GitHub → **Actions** → **Update Amaru pin** → **Run workflow**.
2. The workflow calls [`scripts/update-amaru.sh`](../scripts/update-amaru.sh), which:
   - reads the latest `pragma-org/amaru` GitHub release,
   - resolves `ghcr.io/pragma-org/amaru:<tag>` linux/amd64 + linux/arm64,
   - rewrites the pin in `docker-compose.yml`, bumps `umbrel-app.yml` (`<amaru-version>-1`),
   - runs [`scripts/validate-store.sh`](../scripts/validate-store.sh),
   - opens a **pull request** against `main` (never pushes to `main`).
3. Review the PR, wait for CI, merge. Umbrel devices pick up the new pin on the next store refresh.

Local dry run:

```sh
./scripts/update-amaru.sh --dry-run
```

Optional weekly schedule is in [`.github/workflows/update-amaru.yml`](../.github/workflows/update-amaru.yml) (`workflow_dispatch` + cron). Turn the cron off in the GitHub UI if you only want manual runs.

`AMARU_DB_CHAIN_AUTOMATIC_MIGRATION=true` is set so Amaru can migrate the chain store forward on upgrade. Back up `data/amaru` before jumping across a release that mentions a ledger/chain format change.

## Dashboard image

Source: [`amaru-dashboard/`](../amaru-dashboard/). Publish workflow: [`.github/workflows/publish-amaru-dashboard.yml`](../.github/workflows/publish-amaru-dashboard.yml).

Dashboard **v0.4.2** is tag-only in `docker-compose.yml` until it is published
on `main`. After publish, copy `steps.build.outputs.digest` from the job
summary into `docker-compose.yml` and bump `umbrel-app.yml` to **10.11.20261224-6**.
Keep the GHCR package **public**. Do not invent a digest.

v0.4.1 (superseded) was pinned from [Publish Amaru dashboard run 51964579471](https://github.com/idefy-io/cardano-umbrel-store/actions/runs/51964579471)
(`success` on `0ba7f14`):

```
ghcr.io/idefy-io/amaru-dashboard:0.4.1@sha256:9748bdc8880f3e42401f29c88062b658b0d78be0b5710bae0842d5d00ac5e494
```

Local checks:

```sh
cd amaru-dashboard
go build -o /tmp/amaru-dash .
./smoke-test.sh
```

## Non-goals (this revision)

- No stake pool / block production and no signing keys (Amaru can forge when given KES/VRF/cert; this app does not).
- No Node-to-Client `node.socket` until Amaru ships it.
- No Ogmios / Kupo / Blockfrost / submit-API sidecar.
- No OpenTelemetry collector sidecar (optional later if you want gLiveView-style Prometheus).
