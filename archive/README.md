# Archived IDEFY Umbrel apps

Umbrel only installs apps from **top-level** directories. Everything under
`archive/` is kept for reference and git history. It is **not** listed in the
active IDEFY App Store catalog.

These apps were superseded by **Cardano Node Relay** (`idefy-amaru-relay`,
Rust/Amaru) and are kept for reference only.

Existing installs on an Umbrel are not changed by this archive. They keep
running until the operator uninstalls them from Umbrel.

## Contents

| Path | What | Last live version | Archived |
| --- | --- | --- | --- |
| [`idefy-cardano-dolos/`](idefy-cardano-dolos/) | Cardano Node (Dolos) | `1.6.6-4` | 19 Dec 2026. See [`ARCHIVED.md`](idefy-cardano-dolos/ARCHIVED.md). Dashboard source stays at repo-root [`dashboard/`](../dashboard/) so GHCR rebuilds still work. |
| [`idefy-cardano-relay/`](idefy-cardano-relay/) | Haskell `cardano-node` relay (Preprod, Umbrel port 3202, host P2P 30001) | `11.2.4-7` | 26 Dec 2026. See [`ARCHIVED.md`](idefy-cardano-relay/ARCHIVED.md). |
| [`relay-dashboard/`](relay-dashboard/) | Go dashboard for the Haskell relay (`ghcr.io/idefy-io/cardano-relay-dashboard`) | `0.2.1` | Moved with the app. Nothing active imports it: `amaru-dashboard` is a separate Go module (copied look-and-feel, not a build or runtime dependency). |
| [`idefy-midnight-watch/`](idefy-midnight-watch/) | Midnight Network Watch (Umbrel port 3203) | `0.1.2` | 26 Dec 2026. See [`ARCHIVED.md`](idefy-midnight-watch/ARCHIVED.md). |
| [`midnight-watch/`](midnight-watch/) | Go source for Midnight Watch (`ghcr.io/idefy-io/midnight-watch`) | `0.1.2` | Moved with the app. No remaining active store app references it. |

## Publishing archived dashboard images

Historical GHCR pins stay rebuildable, but **automatic `push` triggers are off**.
Use **Actions → workflow_dispatch** if a pin in an archived `docker-compose.yml`
must be rebuilt:

- Haskell relay: [`.github/workflows/publish-relay-dashboard.yml`](../.github/workflows/publish-relay-dashboard.yml) (context `archive/relay-dashboard/`)
- Midnight Watch: [`.github/workflows/publish-midnight-watch.yml`](../.github/workflows/publish-midnight-watch.yml) (context `archive/midnight-watch/`)
- Dolos (unchanged): [`.github/workflows/publish-dashboard.yml`](../.github/workflows/publish-dashboard.yml) still builds from repo-root `dashboard/` on push
