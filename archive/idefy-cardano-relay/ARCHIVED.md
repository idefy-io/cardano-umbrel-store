# Archived: Cardano Relay Node (Haskell cardano-node 11.2.4)

**Archived 26 December 2026.** This app is kept with full git history rather
than deleted. It is no longer listed as an installable Umbrel app (only
top-level app directories are).

## Why

The Haskell `cardano-node` relay (`idefy-cardano-relay`, Preprod, Umbrel port
3202) was superseded by **Cardano Node Relay** (`idefy-amaru-relay`, powered by
Amaru (Rust), Mainnet-first, Umbrel port 3204). That is the active Cardano app
in this store.

## Companion dashboard

Source lives at [`archive/relay-dashboard/`](../relay-dashboard/).
`idefy-amaru-relay` / `amaru-dashboard` do not depend on it at build or runtime
(`amaru-dashboard` is its own Go module and GHCR image).

Files in this directory, including `umbrel-app.yml` version `11.2.4-7`, are
unchanged from the last live release except this note and README path updates
after the move.
