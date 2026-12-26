# IDEFY Community App Store

Umbrel Community App Store for Cardano (and related) home-node apps, packaged
by IDEFY.

- Store repo: <https://github.com/idefy-io/cardano-umbrel-store>
- Issues: <https://github.com/idefy-io/cardano-umbrel-store/issues>

## Add this store on umbrelOS

Only the Umbrel owner account can add community stores and install apps.

1. Open the **App Store** from the dock.
2. Click the three dots in the top-right corner and select **Community App Stores**.
3. Paste this repository URL and click **Add**:

   ```
   https://github.com/idefy-io/cardano-umbrel-store
   ```

4. Open the **IDEFY** store and install an app.

Community App Stores are not reviewed by the Umbrel team. Only add stores you trust.

## Apps

| App | Directory | Umbrel UI | Host service port | Default network |
| --- | --- | --- | --- | --- |
| Cardano Node Relay (Powered by Amaru (Rust), 2 GiB RAM Mainnet) | [`idefy-amaru-relay/`](idefy-amaru-relay/) | **3204** | **30002** → 3001 (P2P) | **Mainnet** |
| Midnight Proof Server (`proof-server` 9.0.2, Ledger 9) | [`idefy-midnight-proof-server/`](idefy-midnight-proof-server/) | **3205** | **6300** → 6300 (HTTP API) | Ledger 9 (Mainnet / Preview / Preprod) |

Ports left unused so existing installs and common Umbrel apps are not disturbed:
3201 (archived Dolos), 3202 / host 30001 (archived Haskell relay), 3203
(archived Midnight Watch), and host 3001 (Umbrel Ride The Lightning).

Cardano Node Relay (`idefy-amaru-relay`) is a ~2 GiB RAM Mainnet relay powered
by Amaru (Rust). First boot runs Mithril-derived snapshot bootstrap; later
restarts and image upgrades keep `data/amaru`. Weekly beta pins are opened as
pull requests by
[`.github/workflows/update-amaru.yml`](.github/workflows/update-amaru.yml)
(Actions → **Update Amaru pin** → Run workflow). Details:
[`idefy-amaru-relay/README.md`](idefy-amaru-relay/README.md).

Midnight Proof Server (`idefy-midnight-proof-server`) runs Midnight’s
`proof-server` 9.0.2 (Ledger 9) so Midnight.js developers, headless scripts,
and home-lab builders can prove locally on this Umbrel. Clients connect
directly to `http://umbrel.local:6300`. The dashboard is served at port
**3205** behind Umbrel login. Lace Local mode hardcodes
`http://localhost:6300` and needs a local bridge. Do not port-forward 6300
to the public internet.

## Layout

```
cardano-umbrel-store/                  https://github.com/idefy-io/cardano-umbrel-store
  umbrel-app-store.yml                 id: idefy, name: IDEFY
  idefy-amaru-relay/                   Cardano Node Relay — Amaru Rust (Umbrel port 3204)
  idefy-midnight-proof-server/         Midnight Proof Server 9.0.2 (Umbrel port 3205, API 6300)
  amaru-dashboard/                     Cardano Node Relay dashboard source (Go)
  proof-server-dashboard/              Midnight Proof Server dashboard source (Go)
  scripts/validate-store.sh            Manifest, compose, and port uniqueness checks
  scripts/update-amaru.sh              Pin latest Amaru release + GHCR digest
  .github/workflows/validate.yml
  .github/workflows/update-amaru.yml   workflow_dispatch + weekly cron; opens a PR
  .github/workflows/publish-amaru-dashboard.yml
  .github/workflows/publish-proof-server-dashboard.yml
  archive/                             historical; not listed in the Umbrel store
    README.md                          why these apps were archived
    idefy-cardano-relay/               Haskell cardano-node 11.2.4 (26 Dec 2026)
    relay-dashboard/                   Haskell relay dashboard source
    idefy-midnight-watch/              Midnight Network Watch (26 Dec 2026)
    midnight-watch/                    Midnight Watch source
    idefy-cardano-dolos/               archived 19 Dec 2026 (see ARCHIVED.md)
  dashboard/                           archived Dolos dashboard source (kept for GHCR rebuilds)
  .github/workflows/publish-dashboard.yml
```

## Publish dashboard images

Each dashboard image is built and pushed to GHCR (`linux/amd64` + `linux/arm64`,
provenance/SBOM off so the index digest is pin-able):

| Image | Workflow | Trigger |
| --- | --- | --- |
| `ghcr.io/idefy-io/amaru-dashboard` | `publish-amaru-dashboard.yml` | push to `main` on `amaru-dashboard/**` |
| `ghcr.io/idefy-io/proof-server-dashboard` | `publish-proof-server-dashboard.yml` | push to `main` on `proof-server-dashboard/**` |

After a dashboard rebuild, copy `steps.build.outputs.digest` from the job
summary into the matching `docker-compose.yml`. Keep GHCR packages **public**.

Amaru itself is **not** built here. `idefy-amaru-relay/docker-compose.yml` pins
`ghcr.io/pragma-org/amaru:v10.11.20261224` by multi-arch index digest.

Archived dashboard publish workflows (`publish-relay-dashboard.yml`,
`publish-midnight-watch.yml`) are **workflow_dispatch-only**. See
[`archive/README.md`](archive/README.md).

## Local checks

```sh
./scripts/validate-store.sh

cd amaru-dashboard && go test ./... && ./smoke-test.sh
cd ../proof-server-dashboard && go test ./...
```

`./scripts/update-amaru.sh --dry-run` prints the latest Amaru tag and digest
without writing files.

## Archived

Umbrel only installs apps from top-level directories, so anything under
`archive/` is kept for history and is not offered in the IDEFY store. Index:
[`archive/README.md`](archive/README.md).

| App | Path | Notes |
| --- | --- | --- |
| Cardano Relay Node (Haskell `cardano-node` 11.2.4) | [`archive/idefy-cardano-relay/`](archive/idefy-cardano-relay/) | Superseded by Cardano Node Relay (`idefy-amaru-relay`). Archived 26 Dec 2026; see [`ARCHIVED.md`](archive/idefy-cardano-relay/ARCHIVED.md). Dashboard source: [`archive/relay-dashboard/`](archive/relay-dashboard/). |
| Midnight Network Watch | [`archive/idefy-midnight-watch/`](archive/idefy-midnight-watch/) | Archived 26 Dec 2026; see [`ARCHIVED.md`](archive/idefy-midnight-watch/ARCHIVED.md). Source: [`archive/midnight-watch/`](archive/midnight-watch/). |
| Cardano Node (Dolos) `1.6.6-4` | [`archive/idefy-cardano-dolos/`](archive/idefy-cardano-dolos/) | Lightweight TxPipe Dolos data node. Archived 19 Dec 2026; see [`ARCHIVED.md`](archive/idefy-cardano-dolos/ARCHIVED.md). |

The Dolos dashboard image (`ghcr.io/idefy-io/cardano-dolos-dashboard`) is still
published from `dashboard/` by [`.github/workflows/publish-dashboard.yml`](.github/workflows/publish-dashboard.yml)
so historical pins in `archive/idefy-cardano-dolos/docker-compose.yml` remain
rebuildable. That workflow does not watch `archive/idefy-cardano-dolos/**`.
