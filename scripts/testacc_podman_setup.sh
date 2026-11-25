#!/bin/bash
set -e

# starts the Podman API service and exports DOCKER_HOST
. "$(pwd)/scripts/testacc_podman_engine.sh"

podman_service_start

# sets up the registries and the images of the tests with the Podman CLI
bash "$(pwd)"/scripts/testacc_setup.sh

# the service has to read the insecure registries configuration of the setup
podman_service_restart

echo "### Podman is set up, run the tests with DOCKER_HOST=${DOCKER_HOST} ###"
