#!/usr/bin/env bash
set -euo pipefail

repo=NJUPT-SAST/sast-printer
release_api="https://api.github.com/repos/$repo/releases/tags/goprint-production"
cd "${GOPRINT_DEPLOY_DIR:?}"
state="$PWD/.ci-deployment"
mkdir -p "$state"
exec 9>"$state/lock"
flock -n 9 || exit 0

stage=$(mktemp -d "$state/stage.XXXXXXXX")
trap 'rm -rf -- "$stage"' EXIT

status=$(curl -sSL --max-time 15 -o "$stage/release.json" -w '%{http_code}' "$release_api")
[[ "$status" != 404 ]] || exit 0
[[ "$status" == 200 ]] || { echo "Release lookup returned HTTP $status" >&2; exit 1; }

asset=$(python3 - "$stage/release.json" <<'PY'
import json
import re
import sys

with open(sys.argv[1]) as metadata:
    release = json.load(metadata)
for asset in release["assets"]:
    if asset["name"] == "goprint-deployment.tar" and asset["state"] == "uploaded":
        digest = asset.get("digest") or ""
        if not re.fullmatch(r"sha256:[0-9a-f]{64}", digest):
            sys.exit("Production bundle has no valid SHA-256 digest")
        print(asset["id"], digest.removeprefix("sha256:"))
        break
PY
)
[[ -n "$asset" ]] || exit 0
read -r asset_id checksum <<< "$asset"
if [[ -f "$state/attempted-asset" && "$(<"$state/attempted-asset")" == "$asset_id" ]]; then
    exit 0
fi

bundle="$stage/goprint-deployment.tar"
curl -fsSL --connect-timeout 10 --max-time 300 --retry 2 --retry-max-time 320 \
    -o "$bundle" "https://github.com/$repo/releases/download/goprint-production/goprint-deployment.tar"
printf '%s  %s\n' "$checksum" "$bundle" | sha256sum --check --status
tar -xf "$bundle" -C "$stage" -- new_image.tar image-metadata.json docker-compose.deploy.yml .github/scripts/deploy-goprint.sh

sha=$(python3 - "$stage/image-metadata.json" <<'PY'
import json
import re
import sys

with open(sys.argv[1]) as metadata:
    build = json.load(metadata)
sha = build["source_sha"]
if (
    not re.fullmatch(r"[0-9a-f]{40}", sha)
    or build["image_name"] != "sast/sast-goprint"
    or build["image_tag"] != sha[:7]
    or build["source_branch"] != "main"
):
    sys.exit("Invalid production image metadata")
print(sha)
PY
)

cp "$stage/docker-compose.deploy.yml" "$state/compose.tmp"
mv "$state/compose.tmp" docker-compose.deploy.yml
printf '%s\n' "$asset_id" > "$state/attempted.tmp"
mv "$state/attempted.tmp" "$state/attempted-asset"
GOPRINT_SOURCE_SHA="$sha" GOPRINT_IMAGE_TAR="$stage/new_image.tar" IMAGE_TAG="${sha:0:7}" \
    bash "$stage/.github/scripts/deploy-goprint.sh"
printf '%s\n' "$sha" > "$state/deployed-sha.tmp"
mv "$state/deployed-sha.tmp" "$state/deployed-sha"
