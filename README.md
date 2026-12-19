# IDEFY Community App Store

Umbrel Community App Store for **Cardano Data Node (Dolos v1.6.6)** on Cardano Preprod.

- Store repo: <https://github.com/idefy-io/cardano-umbrel-store>
- Issues: <https://github.com/idefy-io/cardano-umbrel-store/issues>
- Dashboard image: `ghcr.io/idefy-io/cardano-dolos-dashboard`

## Add this store on umbrelOS

Only the Umbrel owner account can add community stores and install apps.

1. Open the **App Store** from the dock.
2. Click the three dots in the top-right corner and select **Community App Stores**.
3. Paste this repository URL and click **Add**:

   ```
   https://github.com/idefy-io/cardano-umbrel-store
   ```

4. Open the **IDEFY** store and install **Cardano Data Node (Dolos)**.

The dashboard is served at port **3201** behind Umbrel login. Dolos MiniBF, MiniKupo, UTxO RPC, and the node-to-client socket stay on the internal Umbrel network; nothing is published to your LAN by default.

Community App Stores are not reviewed by the Umbrel team. Only add stores you trust.

## Layout

```
cardano-umbrel-store/                  https://github.com/idefy-io/cardano-umbrel-store
  umbrel-app-store.yml                 id: idefy, name: IDEFY
  idefy-cardano-dolos/
    umbrel-app.yml                     manifest v1, port 3201, category crypto, submitter IDEFY
    docker-compose.yml                 app_proxy -> idefy-cardano-dolos_dashboard_1:8080, dolos, dashboard
    dolos.toml.template                Preprod config (from txpipe/dolos v1.6.6 examples/sync-preprod)
    byron.json.template                Preprod genesis (byte-identical to the v1.6.6 image's
    shelley.json.template                /etc/genesis/preprod/*.json)
    alonzo.json.template
    conway.json.template
    hooks/pre-start                    refreshes config/ before every start; embeds dolos-entrypoint.sh
    config/.gitkeep                    seed dir, mounted read-only at /seed in the dolos container
    data/dolos/.gitkeep                Dolos working dir, mounted at /data
  dashboard/                           status dashboard source (Go, zero dependencies; v0.2 UI,
                                         self-hosted brand fonts + IDEFY marks under dashboard/web/)
  .github/workflows/publish-dashboard.yml
```

## How a fresh install boots

1. umbrelOS copies the whole app folder into the app directory at install, then renders top-level `*.template` files (`envsubst`) on install and on every start.
2. `hooks/pre-start` copies the rendered `dolos.toml` and the four genesis files into `config/`, and writes `config/dolos-entrypoint.sh` from the copy embedded in the hook.
3. The dolos container runs `/bin/bash /seed/dolos-entrypoint.sh` (`config/` mounted read-only at `/seed`; `data/dolos` mounted at `/data`). The script:
   - copies `dolos.toml` + genesis into `/data` (always refreshed, atomic rename);
   - fresh install: `dolos bootstrap mithril --skip-if-data`, then writes the marker `.idefy-bootstrap-complete`;
   - restart after a completed bootstrap: `--skip-if-data` (skips);
   - restart after an interrupted bootstrap (no marker, but stores exist): `dolos bootstrap mithril --force`, which clears partial stores and re-bootstraps; the Mithril download resumes from files already in `./snapshot`;
   - `exec dolos daemon`.
4. The dashboard serves the UI on `:8080` behind the Umbrel proxy (port 3201, Umbrel login required by default).

Why this design:

- umbrelOS 2.1.1 ships docker-compose-plugin 5.6.1, so `depends_on: condition: service_completed_successfully` would work. The single-container entrypoint is still preferred: one lifecycle, no one-shot service whose exit state Compose must track, and bootstrap failures restart the same container under `restart: on-failure`.
- Only directories are bind-mounted. If a bind-mounted host file is missing, Docker creates a directory in its place, which crash-loops the app. A missing directory just appears empty, and the entrypoint exits with a clear `missing /seed/...` error.
- Updates only re-copy `docker-compose.yml`, `*.template`, `exports.sh`, `torrc` and `hooks`. Config kept as top-level templates plus the pre-start hook means config and entrypoint changes reach installed apps on update.
- The entrypoint script is embedded in the hook instead of shipped as a `.template` because `envsubst` blanks every `$VAR` in a shell script.

## Publish the dashboard image

The dashboard image is built and pushed to GHCR by [`.github/workflows/publish-dashboard.yml`](.github/workflows/publish-dashboard.yml).

- **Triggers:** `push` to `main` when `dashboard/**` or the workflow file changes, and `workflow_dispatch`.
- **Platforms:** `linux/amd64` and `linux/arm64`.
- **Tags:**
  - `ghcr.io/idefy-io/cardano-dolos-dashboard:0.3.0` (dashboard v0.3; was `0.1.0` for the first release)
  - `ghcr.io/idefy-io/cardano-dolos-dashboard:latest`

`idefy-cardano-dolos/docker-compose.yml` pins the dashboard to the verified `0.3.0` multi-arch index from [this publish run](https://github.com/idefy-io/cardano-umbrel-store/actions/runs/50526507660):

```yaml
image: ghcr.io/idefy-io/cardano-dolos-dashboard:0.3.0@sha256:bb2464af920fb5441781ed766d24af7a3047956ab1ffa5f0d5e41fa6f08bb2a5
```

After a later dashboard rebuild, copy the new digest from the job summary (`steps.build.outputs.digest`) and update that pin.

### Dashboard v0.3 multi-relay failover architecture

In v0.3, the `dashboard` container also runs a zero-dependency Go raw TCP failover proxy on internal port `:30010` (never exposed on the host). `dolos.toml` points `[upstream].peer_address` at `dashboard:30010`:

- **Multi-operator relay pool:** Defaults to Cardano Foundation (`preprod-node.world.dev.cardano.org:30000`) and Demeter/TxPipe (`relay.cnode-m1.demeter.run:3001`), plus user-configured custom relays persisted in `/dashboard-data/relays.json`.
- **Automatic failover with zero Dolos restart:** Background health probes measure real TCP RTT for standby relays. On active TCP drop/dial failure or chain-tip stall (MiniBF tip age > `STALL_THRESHOLD_SECONDS`), the proxy promotes the healthiest standby and closes the local tunnel so Dolos immediately reconnects and resumes syncing.
- **Volume isolation:** Dolos ledger data remains mounted read-only (`/dolos:ro`), while relay config uses a separate dedicated writable mount (`${APP_DATA_DIR}/data/dashboard:/dashboard-data`). `hooks/pre-start` automatically creates `data/dashboard` and upgrades legacy v0.1/v0.2 `dolos.toml` files cleanly.

### Dashboard v0.3 release flow

1. Merge dashboard source changes to `main`. Because `dashboard/**` changed, the publish workflow builds and pushes `ghcr.io/idefy-io/cardano-dolos-dashboard:0.3.0` and `:latest` (multi-arch).
2. `docker-compose.yml` pins the published `0.3.0` multi-arch index (`linux/amd64` + `linux/arm64`): `ghcr.io/idefy-io/cardano-dolos-dashboard:0.3.0@sha256:bb2464af920fb5441781ed766d24af7a3047956ab1ffa5f0d5e41fa6f08bb2a5`.
3. After a later dashboard rebuild, copy the new multi-arch index digest from the job summary (`steps.build.outputs.digest`) and open a follow-up PR that updates the pin, then run `npm run lint:apps -- idefy-cardano-dolos --check-images`.

Dashboard v0.2 reads `dolos.toml` and the `snapshot/` directory from the already mounted read-only data dir (`/dolos`); no compose volume or environment changes are needed.

In GitHub **Packages**, keep `cardano-dolos-dashboard` **public** so Umbrel devices can pull it without a GHCR login.

## Local dashboard checks

```sh
cd dashboard
go build -o /tmp/dash .
./smoke-test.sh /tmp/dash
```
