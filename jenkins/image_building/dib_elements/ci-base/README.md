# ci-base element

## Overview

This element takes care of installing common packages both for ubuntu and
centos ci images. **ci-base** element utilizes package-installs to declarative
method of installing packages for image build.

## Depends

ci-base element depends following elements.

* [base](https://docs.openstack.org/diskimage-builder/latest/elements/base/README.html)
* [vm](https://docs.openstack.org/diskimage-builder/latest/elements/vm/README.html)
* [devuser](https://docs.openstack.org/diskimage-builder/latest/elements/devuser/README.html)
* [openssh-server](https://docs.openstack.org/diskimage-builder/latest/elements/openssh-server/README.html)
* [pkg-map](https://docs.openstack.org/diskimage-builder/latest/elements/pkg-map/README.html)
* [package-installs](https://docs.openstack.org/diskimage-builder/latest/elements/package-installs/README.html)
* [cloud-init-datasources](https://opendev.org/openstack/diskimage-builder/src/branch/master/diskimage_builder/elements/cloud-init-datasources)

## Pre-pulled container images

`post-install.d/80-pre-pull-images` puts the Docker Hub images that the CI jobs
use into the CI image. Then the jobs do not pull these images from Docker Hub.

1. At build time, the script saves each image as an OCI archive in
   `/opt/metal3-ci/images`. The DIB chroot has no running Docker daemon, thus
   the script uses `skopeo`.
1. At boot, the `metal3-load-images` unit loads the archives into Docker and
   deletes them. `jenkins/scripts/dynamic_worker_workflow/test_env.sh` waits
   for this unit.

The images are pinned by digest in `KIND_NODE_IMAGE` and
`DOCKER_REGISTRY_IMAGE`. A build can override them. The script also writes the
values to `/etc/metal3-ci/images.env`, and `test_env.sh` exports them, so the
CI jobs use the images that the CI image has. To change a version, change the
value in the script and build a new CI image.

The script keeps the original index digests. This needs the containerd image
store in Docker (`containerd-snapshotter` in `/etc/docker/daemon.json`). If
`daemon.json` does not enable it, the script does nothing. This is the case for
the Leap CI image, which uses podman.
