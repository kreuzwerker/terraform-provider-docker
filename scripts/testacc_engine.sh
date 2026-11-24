#!/bin/bash
# Resolves the container CLI and the container engine for the acceptance test scripts.
# It is sourced by testacc_setup.sh and testacc_cleanup.sh and provides
#
#   CONTAINER_CLI     the CLI to use: $TEST_CONTAINER_CLI if set, 'podman' if the
#                     engine is Podman and the Podman CLI is installed, otherwise 'docker'
#   ENGINE_IS_PODMAN  'true' if the engine is Podman, otherwise 'false'
#   container_cli     runs the CLI against the engine, use it instead of 'docker'

# Returns 0 if the given CLI is the Podman CLI
is_podman_cli() {
  case "$(basename "$1")" in
    podman|podman-*) return 0;;
    *)               return 1;;
  esac
}

# The Podman CLI is run as a remote client if DOCKER_HOST points to the engine,
# so the scripts use the same engine as the provider does in the tests.
container_cli() {
  if is_podman_cli "$CONTAINER_CLI"; then
    case "${DOCKER_HOST:-}" in
      unix://*|tcp://*) "$CONTAINER_CLI" --remote --url "$DOCKER_HOST" "$@"; return $?;;
    esac
  fi
  "$CONTAINER_CLI" "$@"
}

# Returns 0 if the engine the given CLI talks to is Podman
engine_is_podman() {
  (CONTAINER_CLI="$1"; container_cli version 2>/dev/null) | grep -q "Podman Engine"
}

if [ -n "${TEST_CONTAINER_CLI:-}" ]; then
  CONTAINER_CLI="$TEST_CONTAINER_CLI"
elif docker version > /dev/null 2>&1; then
  CONTAINER_CLI="docker"
  # the Docker CLI works with Podman as well, but the Podman CLI is preferred
  if engine_is_podman docker && command -v podman > /dev/null 2>&1; then
    CONTAINER_CLI="podman"
  fi
elif command -v podman > /dev/null 2>&1; then
  CONTAINER_CLI="podman"
else
  CONTAINER_CLI="docker"
fi

ENGINE_IS_PODMAN="false"
if engine_is_podman "$CONTAINER_CLI"; then
  ENGINE_IS_PODMAN="true"
fi

# Podman does not treat registries on 127.0.0.0/8 as insecure like Docker does.
# The registries of the acceptance tests use a self signed certificate or plain http,
# so they are marked as insecure with this drop-in for the time of the tests.
podman_registries_conf() {
  if [ "$(id -u)" = "0" ]; then
    echo "/etc/containers/registries.conf.d/99-tftest-registries.conf"
  else
    echo "${HOME}/.config/containers/registries.conf.d/99-tftest-registries.conf"
  fi
}

echo "### using container CLI '${CONTAINER_CLI}' (Podman engine: ${ENGINE_IS_PODMAN}) ###"
