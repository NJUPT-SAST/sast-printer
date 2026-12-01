#!/usr/bin/env bash
set -euo pipefail

if [[ ${1:-} == --help ]]; then
    printf '%s\n' 'Usage: ./deploy.sh' \
        'Build origin/main and deploy GoPrint over SSH from the campus network.' \
        'Override the SSH destination with GOPRINT_SSH_TARGET (default: sast@192.168.101.37).'
    exit 0
fi
if (( $# != 0 )); then
    printf '%s\n' 'Usage: ./deploy.sh' >&2
    exit 2
fi

cd "$(dirname "${BASH_SOURCE[0]}")"
target=${GOPRINT_SSH_TARGET:-sast@192.168.101.37}
ssh_options=(-o StrictHostKeyChecking=yes -o ConnectTimeout=10)
git fetch --no-tags origin main
sha=$(git rev-parse FETCH_HEAD)
image="sast/sast-goprint:${sha:0:7}"

work=$(mktemp -d)
stage=
cleanup() {
    if [[ -n "$stage" ]]; then
        ssh "${ssh_options[@]}" -- "$target" bash -s -- "$stage" <<'REMOTE' || true
set -eu
rm -f -- "$1/new_image.tar" "$1/docker-compose.deploy.yml" "$1/deploy-goprint.sh"
rmdir -- "$1"
REMOTE
    fi
    rm -rf -- "$work"
}
trap cleanup EXIT

mkdir "$work/src"
git archive "$sha" | tar -xf - -C "$work/src"
printf '%s\n' "$sha" > "$work/src/public/build-version.txt"
docker build --platform linux/amd64 --tag "$image" "$work/src"
docker image save --output "$work/new_image.tar" "$image"

candidate=$(ssh "${ssh_options[@]}" -- "$target" bash -s <<'REMOTE'
set -eu
cd "$HOME/sast-goprint"
test -s docker-compose.yml
test "$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project.working_dir"}}' sast-goprint)" = "$PWD"
umask 077
mktemp -d "$PWD/.deploy.XXXXXXXX"
REMOTE
)
[[ "$candidate" =~ ^/[a-zA-Z0-9_./-]+/\.deploy\.[a-zA-Z0-9]+$ ]]
stage=$candidate
scp "${ssh_options[@]}" -- "$work/new_image.tar" "$work/src/docker-compose.deploy.yml" \
    "$work/src/.github/scripts/deploy-goprint.sh" "$target:$stage/"

ssh "${ssh_options[@]}" -- "$target" bash -s -- "$stage" "$sha" <<'REMOTE'
set -euo pipefail
stage=$1
sha=$2
cd "${stage%/*}"
umask 077
exec 9>.deploy.lock
flock 9
cp -- "$stage/docker-compose.deploy.yml" docker-compose.deploy.yml
GOPRINT_DEPLOY_DIR="$PWD" GOPRINT_IMAGE_TAR="$stage/new_image.tar" GOPRINT_SOURCE_SHA="$sha" \
    GOPRINT_PUBLIC_URL=https://cloud-print.sast.fun:4433 IMAGE_TAG="${sha:0:7}" \
    bash "$stage/deploy-goprint.sh" 2>&1 | tee .deploy-last.log
REMOTE
