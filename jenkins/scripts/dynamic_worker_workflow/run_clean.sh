#!/usr/bin/env bash

set -eux

IMAGE_OS="${IMAGE_OS:-ubuntu}"

if [[ "${IMAGE_OS}" == "ubuntu" ]]; then
    export CONTAINER_RUNTIME="docker"
    export BOOTSTRAP_CLUSTER="kind"
else
    export BOOTSTRAP_CLUSTER="minikube"
    export CONTAINER_RUNTIME="podman"
fi

# CAPM3 always uses docker and kind regardless of image OS, starting with the
# release-1.15 branch.
if [[ "${REPO_NAME}" == "cluster-api-provider-metal3" ]] &&
   { [[ "${REPO_BRANCH}" == "main" ]] || [[ "${REPO_BRANCH}" == "release-1.15" ]]; }; then
    export CONTAINER_RUNTIME="docker"
    export BOOTSTRAP_CLUSTER="kind"
fi

if [[ "${REPO_NAME}" == "metal3-dev-env" ]] ||
   [[ "${REPO_NAME}" == "cluster-api-provider-metal3" ]] \
    ; then
    pushd "${HOME}/tested_repo"
else
    pushd "${HOME}/metal3"
fi

make clean

# Clean up test related files and directories
sudo rm -rf /home/metal3ci/tested_repo
sudo rm -rf /home/metal3ci/metal3
sudo rm -rf /opt/metal3-dev-env/*
sudo rm -rf /home/metal3ci/go/src/github.com/metal3-io/*
sudo rm -rf /home/metal3ci/.config/cluster-api/*

# Clean up Docker containers and images
sudo "${CONTAINER_RUNTIME}" container prune --force
sudo "${CONTAINER_RUNTIME}" image prune --force --all
sudo "${CONTAINER_RUNTIME}" volume prune --force
sudo "${CONTAINER_RUNTIME}" system prune --force --all
