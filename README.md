# IDEFY Community App Store

Umbrel Community App Store for **Cardano Relay Node**, the active Cardano app
in this store (`idefy-cardano-relay`, Haskell cardano-node 11.2.4).

- Store repo: <https://github.com/idefy-io/cardano-umbrel-store>
- Issues: <https://github.com/idefy-io/cardano-umbrel-store/issues>
- Relay dashboard image: `ghcr.io/idefy-io/cardano-relay-dashboard`

## Add this store on umbrelOS

Only the Umbrel owner account can add community stores and install apps.

1. Open the **App Store** from the dock.
2. Click the three dots in the top-right corner and select **Community App Stores**.
3. Paste this repository URL and click **Add**:

   ```
   https://github.com/idefy-io/cardano-umbrel-store
   ```

4. Open the **IDEFY** store and install **Cardano Relay Node**.

The relay dashboard is served at port **3202** behind Umbrel login. Cardano P2P
on the node is outbound-only by default; host port **30001** maps to container
TCP 3001. No API sidecars (Ogmios, Kupo, Submit API, Blockfrost) are included.

Community App Stores are not reviewed by the Umbrel team. Only add stores you trust.

## Layout

```
cardano-umbrel-store/                  https://github.com/idefy-io/cardano-umbrel-store
  umbrel-app-store.yml                 id: idefy, name: IDEFY
  idefy-cardano-relay/                 active app (Umbrel port 3202)
    umbrel-app.yml                     manifest v1, category crypto, submitter IDEFY
    docker-compose.yml                 app_proxy -> idefy-cardano-relay_dashboard_1:3202, node, dashboard
    hooks/pre-start                    writes config/ and relay-entrypoint.sh
    topology.preprod.json.template     P2P topology (Preprod default)
    topology.mainnet.json.template
    config.lsm.overlay.json.template   cardano-node 11.2.4 overlay (V2InMemory)
  relay-dashboard/                     relay status dashboard source (Go)
  .github/workflows/publish-relay-dashboard.yml
  archive/
    idefy-cardano-dolos/               archived 19 Dec 2026 (see ARCHIVED.md)
  dashboard/                           archived Dolos dashboard source (kept for GHCR rebuilds)
  .github/workflows/publish-dashboard.yml
```

App details, hardware notes, and inbound P2P opt-in live in
[`idefy-cardano-relay/README.md`](idefy-cardano-relay/README.md).

## Publish the relay dashboard image

The relay dashboard image is built and pushed to GHCR by
[`.github/workflows/publish-relay-dashboard.yml`](.github/workflows/publish-relay-dashboard.yml).

- **Triggers:** `push` to `main` when `relay-dashboard/**` or the workflow file changes, and `workflow_dispatch`.
- **Platforms:** `linux/amd64` and `linux/arm64`.
- **Tags:**
  - `ghcr.io/idefy-io/cardano-relay-dashboard:0.1.1`
  - `ghcr.io/idefy-io/cardano-relay-dashboard:latest`

`idefy-cardano-relay/docker-compose.yml` pins the dashboard to the verified
`0.1.1` multi-arch index from [this publish run](https://github.com/idefy-io/cardano-umbrel-store/actions/runs/50541927661):

```yaml
image: ghcr.io/idefy-io/cardano-relay-dashboard:0.1.1@sha256:1c1a098c6fa862123f259315f95e6792c2b7512de28bb58ebcaa5fef1f216b55
```

After a later dashboard rebuild, copy the new digest from the job summary
(`steps.build.outputs.digest`) and update that pin.

In GitHub **Packages**, keep `cardano-relay-dashboard` **public** so Umbrel
devices can pull it without a GHCR login.

## Local relay dashboard checks

```sh
cd relay-dashboard
go build -o /tmp/relay-dash .
./smoke-test.sh
```

## Archived

Umbrel only installs apps from top-level directories, so anything under
`archive/` is kept for history and is not offered in the IDEFY store.

| App | Path | Notes |
| --- | --- | --- |
| Cardano Node (Dolos) `1.6.6-4` | [`archive/idefy-cardano-dolos/`](archive/idefy-cardano-dolos/) | Lightweight TxPipe Dolos data node. Archived 19 Dec 2026; see [`ARCHIVED.md`](archive/idefy-cardano-dolos/ARCHIVED.md). |

The Dolos dashboard image (`ghcr.io/idefy-io/cardano-dolos-dashboard`) is still
published from `dashboard/` by [`.github/workflows/publish-dashboard.yml`](.github/workflows/publish-dashboard.yml)
so historical pins in `archive/idefy-cardano-dolos/docker-compose.yml` remain
rebuildable. That workflow does not watch `archive/idefy-cardano-dolos/**`.
