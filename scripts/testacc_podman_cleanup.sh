#!/bin/bash
set -e

# starts the Podman API service and exports DOCKER_HOST
. "$(pwd)/scripts/testacc_podman_engine.sh"

# the service is needed to remove the resources of the tests
podman_service_start

bash "$(pwd)"/scripts/testacc_cleanup.sh

podman_service_stop
