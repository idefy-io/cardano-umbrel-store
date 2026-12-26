#!/usr/bin/env bash
# Pin the latest pragma-org/amaru GitHub release + ghcr.io multi-arch digest
# into idefy-amaru-relay/. Never pushes to main; the Actions workflow opens a PR.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
COMPOSE="$ROOT/idefy-amaru-relay/docker-compose.yml"
MANIFEST="$ROOT/idefy-amaru-relay/umbrel-app.yml"
IMAGE_REPO="ghcr.io/pragma-org/amaru"
RELEASE_API="https://api.github.com/repos/pragma-org/amaru/releases"

DRY_RUN=0
FORCE=0
REQUESTED_TAG=""

usage() {
  cat <<'EOF'
Usage: scripts/update-amaru.sh [--dry-run] [--force] [--tag v10.11.YYYYMMDD]

  --dry-run   Print the new pin without writing files.
  --force     Rewrite files even if the digest is unchanged.
  --tag       Use this release tag instead of GitHub "latest".
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --dry-run) DRY_RUN=1; shift ;;
    --force) FORCE=1; shift ;;
    --tag) REQUESTED_TAG="${2:-}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown arg: $1" >&2; usage; exit 2 ;;
  esac
done

need() { command -v "$1" >/dev/null || { echo "missing $1" >&2; exit 1; }; }
need curl
need jq
need python3

auth_headers=()
if [[ -n "${GITHUB_TOKEN:-${GH_TOKEN:-}}" ]]; then
  auth_headers=(-H "Authorization: Bearer ${GITHUB_TOKEN:-${GH_TOKEN}}")
fi

if [[ -n "$REQUESTED_TAG" ]]; then
  TAG="$REQUESTED_TAG"
  REL_JSON="$(curl -fsSL "${auth_headers[@]}" "$RELEASE_API/tags/${TAG}")"
else
  # Amaru weekly betas are published as full releases (prerelease=false) even
  # when the title is 10.11.YYYYMMDD^beta. /releases/latest therefore works.
  # Fall back to the first non-draft release if /latest 404s.
  if ! REL_JSON="$(curl -fsSL "${auth_headers[@]}" "$RELEASE_API/latest")"; then
    REL_JSON="$(curl -fsSL "${auth_headers[@]}" "$RELEASE_API?per_page=10" | jq '[.[] | select(.draft==false)][0]')"
  fi
  TAG="$(echo "$REL_JSON" | jq -r '.tag_name')"
fi

if [[ ! "$TAG" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "refusing unexpected tag: ${TAG}" >&2
  exit 1
fi

VERSION="${TAG#v}"
REL_NAME="$(echo "$REL_JSON" | jq -r '.name // empty')"
REL_URL="$(echo "$REL_JSON" | jq -r '.html_url // empty')"
echo "Release: ${REL_NAME:-$TAG}"
echo "Tag:     $TAG"
echo "URL:     $REL_URL"

# Resolve the OCI index digest (linux/amd64 + linux/arm64).
TOKEN="$(curl -fsSL "https://ghcr.io/token?service=ghcr.io&scope=repository:pragma-org/amaru:pull" | jq -r .token)"
INDEX_JSON="$(curl -fsSL \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Accept: application/vnd.oci.image.index.v1+json" \
  "https://ghcr.io/v2/pragma-org/amaru/manifests/${TAG}")"
INDEX_DIGEST="$(curl -fsSI \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Accept: application/vnd.oci.image.index.v1+json" \
  "https://ghcr.io/v2/pragma-org/amaru/manifests/${TAG}" \
  | tr -d '\r' | awk -F': ' 'tolower($1)=="docker-content-digest"{print $2; exit}')"

if [[ ! "$INDEX_DIGEST" =~ ^sha256:[0-9a-f]{64}$ ]]; then
  echo "could not resolve index digest for ${IMAGE_REPO}:${TAG}" >&2
  exit 1
fi

AMD64="$(echo "$INDEX_JSON" | jq -r '.manifests[] | select(.platform.os=="linux" and .platform.architecture=="amd64") | .digest' | head -n1)"
ARM64="$(echo "$INDEX_JSON" | jq -r '.manifests[] | select(.platform.os=="linux" and .platform.architecture=="arm64") | .digest' | head -n1)"
if [[ -z "$AMD64" || -z "$ARM64" ]]; then
  echo "refusing to pin ${TAG}: missing linux/amd64 or linux/arm64 in the index" >&2
  echo "$INDEX_JSON" | jq '.manifests' >&2
  exit 1
fi

echo "Index:   $INDEX_DIGEST"
echo " amd64:  $AMD64"
echo " arm64:  $ARM64"

CURRENT_IMAGE="$(awk '/image: ghcr.io\/pragma-org\/amaru:/{print $2; exit}' "$COMPOSE")"
if [[ "$CURRENT_IMAGE" == "${IMAGE_REPO}:${TAG}@${INDEX_DIGEST}" && "$FORCE" -eq 0 ]]; then
  echo "Already pinned to ${CURRENT_IMAGE}"
  exit 0
fi

if [[ "$DRY_RUN" -eq 1 ]]; then
  echo
  echo "Would pin:"
  echo "  image: ${IMAGE_REPO}:${TAG}@${INDEX_DIGEST}"
  echo "  umbrel-app.yml version: ${VERSION}-1"
  exit 0
fi

python3 - "$COMPOSE" "$MANIFEST" "$TAG" "$VERSION" "$INDEX_DIGEST" "$AMD64" "$ARM64" "$REL_NAME" "$REL_URL" <<'PY'
import pathlib, re, sys, datetime

compose, manifest, tag, version, digest, amd64, arm64, rel_name, rel_url = sys.argv[1:]
image = f"ghcr.io/pragma-org/amaru:{tag}@{digest}"
today = datetime.date.today().strftime("%d %b %Y")

c = pathlib.Path(compose).read_text(encoding="utf-8")
c = re.sub(
    r"  # PRAGMA Amaru v[^\n]+\n(?:  #[^\n]*\n)*",
    (
        f"  # PRAGMA Amaru {tag} ({rel_name or tag}). Official multi-arch\n"
        f"  # image from ghcr.io/pragma-org/amaru (linux/amd64 + linux/arm64).\n"
        f"  # Verified anonymously on GHCR {today}:\n"
        f"  # index {digest}\n"
        f"  #   linux/amd64 {amd64}\n"
        f"  #   linux/arm64 {arm64}\n"
        f"  # The index also lists OCI attestation manifests (os/arch unknown); Docker\n"
        f"  # selects the matching linux platform and ignores those.\n"
        f"  #\n"
        f"  # hooks/pre-start writes amaru-entrypoint.sh into config/ (mounted read-only\n"
        f"  # at /seed). The entrypoint runs `amaru node bootstrap` on first start when\n"
        f"  # chain/ledger dirs are empty, then `amaru node run`. Synced state lives on\n"
        f"  # the data volume, so image upgrades do not re-bootstrap.\n"
    ),
    c,
    count=1,
)
c = re.sub(
    r"image: ghcr.io/pragma-org/amaru:\S+",
    f"image: {image}",
    c,
    count=1,
)
c = re.sub(r"AMARU_IMAGE_TAG: \S+", f"AMARU_IMAGE_TAG: {tag}", c)
c = re.sub(r"AMARU_IMAGE_DIGEST: \S+", f"AMARU_IMAGE_DIGEST: {digest}", c)
c = re.sub(r'AMARU_VERSION: "[^"]+"', f'AMARU_VERSION: "{version}"', c)
pathlib.Path(compose).write_text(c, encoding="utf-8")

m = pathlib.Path(manifest).read_text(encoding="utf-8")
m = re.sub(r'^version: "[^"]+"', f'version: "{version}-1"', m, count=1, flags=re.M)
notes = (
    "releaseNotes: >-\n"
    f"  Bumps Amaru to {tag} ({rel_name or tag}).\n\n"
    f"  - Image {image}\n"
    f"  - linux/amd64 {amd64}\n"
    f"  - linux/arm64 {arm64}\n"
    f"  - Release: {rel_url or 'https://github.com/pragma-org/amaru/releases'}\n\n"
    "  Chain/ledger data on the Umbrel volume is preserved. First-boot Mithril\n"
    "  bootstrap still runs only when those folders are empty.\n"
)
m = re.sub(r"releaseNotes: >-.*?developer:", notes + "developer:", m, count=1, flags=re.S)
pathlib.Path(manifest).write_text(m, encoding="utf-8")
print(f"Updated {compose} and {manifest}")
PY

chmod +x "$ROOT/scripts/validate-store.sh"
"$ROOT/scripts/validate-store.sh"
echo "Update complete. Open a PR; do not push to main."
