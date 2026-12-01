#!/usr/bin/env bash
set -euo pipefail

cd "${GOPRINT_DEPLOY_DIR:?}"
image_tar=${GOPRINT_IMAGE_TAR:?}
public_url=${GOPRINT_PUBLIC_URL:?}
source_sha=${GOPRINT_SOURCE_SHA:?}
[[ "$source_sha" =~ ^[0-9a-f]{40}$ && "$IMAGE_TAG" == "${source_sha:0:7}" ]]
image=sast/sast-goprint
compose_file=
for candidate in compose.yaml compose.yml docker-compose.yml docker-compose.yaml; do
    if [[ -f "$candidate" ]]; then
        compose_file=$candidate
        break
    fi
done
test -n "$compose_file"
compose=(docker compose -f "$compose_file" -f docker-compose.deploy.yml)
"${compose[@]}" config --quiet

container=$("${compose[@]}" ps -aq goprint)
previous=
if [[ -n "$container" ]]; then
    previous=$(docker inspect --format '{{.Image}}' "$container")
    docker tag "$previous" "$image:backup"
fi

docker load -i "$image_tar"
new_id=$(docker image inspect --format '{{.Id}}' "$image:$IMAGE_TAG")
docker tag "$new_id" "$image:current"

if "${compose[@]}" up -d --no-build --pull never --no-deps goprint; then
    for attempt in {1..30}; do
        container=$("${compose[@]}" ps -q goprint)
        if [[ -n "$container" ]] &&
            [[ "$(docker inspect --format '{{.Image}}' "$container")" == "$new_id" ]] &&
            docker exec "$container" wget -q -O /dev/null http://127.0.0.1:5001/health &&
            [[ "$(curl -fsS --max-time 4 -H 'Cache-Control: no-cache' "${public_url%/}/build-version.txt?sha=$source_sha")" == "$source_sha" ]]; then
            echo "GoPrint deployed and healthy: $IMAGE_TAG"
            exit 0
        fi
        sleep 2
    done
fi

echo "GoPrint failed to start; rolling back" >&2
"${compose[@]}" logs --tail 50 goprint >&2 || true
if [[ -n "$previous" ]]; then
    docker tag "$previous" "$image:current"
    "${compose[@]}" up -d --no-build --pull never --no-deps goprint
else
    "${compose[@]}" stop goprint
fi
exit 1
