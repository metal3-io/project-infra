#!/bin/sh

set -eux

IS_CONTAINER="${IS_CONTAINER:-false}"
CONTAINER_RUNTIME="${CONTAINER_RUNTIME:-podman}"

if [ "${IS_CONTAINER}" != "false" ]; then
    TOP_DIR="${1:-.}"
    find "${TOP_DIR}" -path ./vendor -prune -o -name '*.sh' -type f -exec shellcheck -s bash {} \+
else
    "${CONTAINER_RUNTIME}" run --rm \
        --env IS_CONTAINER=TRUE \
        --volume "${PWD}:/workdir:ro,z" \
        --entrypoint sh \
        --workdir /workdir \
        docker.io/koalaman/shellcheck-alpine:v0.12.0@sha256:6c27438a73fe4eefccc8ec6043f212f3fa13c29d7588abc24338ecd11c4245dd \
        /workdir/hack/shellcheck.sh "$@"
fi
