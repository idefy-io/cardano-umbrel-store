# IDEFY Midnight Proof Server

Status: **Installable** from the [IDEFY Cardano Umbrel Community App Store](../README.md). Store id is `idefy-midnight-proof-server`. The dashboard image is published and digest-pinned.

This app runs [Midnight Proof Server 9.0.2](https://docs.midnight.network/guides/local-proving) (Ledger 9) on Umbrel port **3205**, with the proving HTTP API on host **TCP 6300**. It is for **Midnight.js developers, headless scripts, and home-lab builders** whose clients connect directly to `http://umbrel.local:6300`. Zero-knowledge proving stays on this hardware for Mainnet, Preprod, and Preview.

## Architecture

```
umbrel app_proxy (port 3205, Umbrel login required)
        │
        ▼
dashboard  ── GET ──►  proof-server:6300 /version
(proof-server-dashboard,           /proof-versions
 Go, Concept 4 UI, :3205)          /health
                                   /ready
                     + read-only   /var/cache/midnight/zk-params
                                  │
                                  ▼
                     proof-server: midnightntwrk/proof-server:9.0.2
                     (digest-pinned)
                     HTTP API 0.0.0.0:6300  (host 6300)
```

| Service | Image | Limits | Storage |
| --- | --- | --- | --- |
| `proof-server` | `midnightntwrk/proof-server:9.0.2` (digest-pinned in `docker-compose.yml`) | 4 GiB RAM, 2 CPU | `data/zk-params` → `/var/cache/midnight/zk-params` |
| `dashboard` | `ghcr.io/idefy-io/proof-server-dashboard:0.1.2` (digest-pinned in `docker-compose.yml`) | 128 MiB RAM, 0.25 CPU | `data/zk-params` read-only |

The upstream proof-server entrypoint is unchanged. The dashboard polls the public telemetry endpoints and tails its own probe log. It never wraps the proving process and never reads request bodies.

### Data layout (survives image upgrades)

```
data/zk-params/     public proving parameters (MIDNIGHT_PP)
```

These files are public and the same for everyone. Your wallet keys and proof requests are not stored here.

### Startup flow

1. `hooks/pre-start` creates `data/zk-params` owned by uid 1000.
2. Proof Server 9.0.2 listens on container TCP 6300. On first start it downloads public parameters from `https://srs.midnight.network/` into the cache. Later starts reuse the cache.
3. The Go dashboard serves the UI on `:3205` behind the Umbrel proxy and probes `http://proof-server:6300`.

## Ports

| What | Where | Notes |
| --- | --- | --- |
| Dashboard (Umbrel UI) | host / app **3205** | Behind Umbrel login via `app_proxy` |
| Proof server HTTP API | host **6300** → container **6300** | Midnight.js / scripts. No auth, no TLS |

### Connect Midnight.js, scripts, and home-lab clients

Clients on your LAN talk to the proving HTTP API directly:

```
http://umbrel.local:6300
```

Midnight.js provider snippet:

```
httpClientProofProvider('http://umbrel.local:6300', zkConfigProvider)
```

Health check:

```
curl http://umbrel.local:6300/ready
```

**Lace wallet Local mode** hardcodes `http://localhost:6300`, so a LAN URL will not work. Run a local bridge on the machine that runs Lace.

SSH tunnel (recommended, encrypted):

```
ssh -N -L 6300:localhost:6300 umbrel@umbrel.local
```

Windows `netsh` forward (Admin PowerShell, persistent, unencrypted LAN-only):

```
netsh interface portproxy add v4tov4 listenaddress=127.0.0.1 listenport=6300 connectaddress=umbrel.local connectport=6300
```

The proof server has **no built-in authentication or TLS**. Keep it on your home LAN or Tailscale — **never port-forward port 6300 to the public internet**.

## Hardware

From Midnight’s proof-server 9.0.2 notes (Apple M4 / 16 GiB reference; your circuits will differ):

| Circuit `k` | Peak RAM (one worker) |
| --- | --- |
| 13 | ~194 MiB |
| 16 | ~1.3 GiB |
| 18 | ~5 GiB |

This app caps the container at **4 GiB** and leaves proving workers at the image default (2) so a 16 GB Umbrel can still run Bitcoin Core, Bassin, Electrs, and Cardano Node Relay. Large `k` 18 proofs may need a higher cap; that is a compose change, not the default.

## Image pin

Verified anonymously from `registry-1.docker.io` on 26 Dec 2026
(`Accept: application/vnd.docker.distribution.manifest.list.v2+json`):

| | Digest |
| --- | --- |
| index | `sha256:787ef99db4b4706eb14d94ad389ca45f1c09bcdf740afecb01899bfbda63dc64` |
| linux/amd64 | `sha256:fe574d008ba220d63bd0f2ad1969b85b21da9a7ee29e79406271404432a2c0f2` |
| linux/arm64 | `sha256:aa9a984102f3ba0d2de1c63ee36ea91f2129a20ed8c74d16475141d5545b7ba9` |

Also published as `ghcr.io/midnight-ntwrk/proof-server:9.0.2` with the same index digest (Midnight Ledger `proof-server-9.0.2` release).

Dashboard **v0.1.2** (Settings → Connections Copy buttons for the LAN
endpoint, Midnight.js snippet, health curl, SSH tunnel, and Windows netsh
forward) is published and digest-pinned. Verified from
[Publish proof-server dashboard run 51968489496](https://github.com/idefy-io/cardano-umbrel-store/actions/runs/51968489496)
(`success` on `15d9cd9`) and an anonymous GHCR OCI index fetch
(`Accept: application/vnd.oci.image.index.v1+json`):

| | Digest |
| --- | --- |
| index | `sha256:c711dceb51dc68a6285f753a8c728d6671c94421ca5e21bbff3388d1aaed1d9b` |
| linux/amd64 | `sha256:2ac3f7126788511571cf941a1c7b58d7d1f83c098bded21500e281970a775681` |
| linux/arm64 | `sha256:24d173080a49fb348a27d918e5ef2f80702c56bdb78f51968e41c36e433d7fc0` |

```
ghcr.io/idefy-io/proof-server-dashboard:0.1.2@sha256:c711dceb51dc68a6285f753a8c728d6671c94421ca5e21bbff3388d1aaed1d9b
```

Keep the GHCR package **public**.

v0.1.1 (superseded) was pinned from
[Publish proof-server dashboard run 51961243918](https://github.com/idefy-io/cardano-umbrel-store/actions/runs/51961243918)
(`success` on `69d397e`) and an anonymous GHCR OCI index fetch
(`Accept: application/vnd.oci.image.index.v1+json`):

| | Digest |
| --- | --- |
| index | `sha256:b01c4ad859e6fcf55224ea6f9c0d71f8cd0cd428d7c4c2177fc54627e0392639` |
| linux/amd64 | `sha256:59f1517a38fef5b94ffd7e12c9715727d344ec74aba9a094bf75e3a60e8d86ed` |
| linux/arm64 | `sha256:1a958039d06d66173d7c9b0e0e25383cda216d6e628f36ec6d7791cfe4746b3b` |

```
ghcr.io/idefy-io/proof-server-dashboard:0.1.1@sha256:b01c4ad859e6fcf55224ea6f9c0d71f8cd0cd428d7c4c2177fc54627e0392639
```

v0.1.0 (superseded) was pinned from [Publish proof-server dashboard run 51959802088](https://github.com/idefy-io/cardano-umbrel-store/actions/runs/51959802088):

```
ghcr.io/idefy-io/proof-server-dashboard:0.1.0@sha256:2325c18b3610a23aa9a93456beb35dcb37363bae2b82430488b92887d7cc1fb0
```
