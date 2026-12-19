#!/bin/bash
set -e

log() {
  echo "####################"
  echo "## ->  $1 "
  echo "####################"
}

setup() {
  bash "$(pwd)"/scripts/testacc_podman_setup.sh
}

run() {
  # exports DOCKER_HOST with the socket of the Podman API service started by the setup
  . "$(pwd)/scripts/testacc_podman_engine.sh"

  go clean -testcache
  # the packages share the engine, so they are tested one after another
  # shellcheck disable=SC2086 # TESTARGS holds several arguments, e.g. TESTARGS='-run TestAccDockerNetwork'
  TF_ACC=1 go test ./internal/... -v -p 1 -timeout 120m ${TESTARGS}

  # keep the return value for the scripts to fail and clean properly
  return $?
}

cleanup() {
  bash "$(pwd)"/scripts/testacc_podman_cleanup.sh
}

## main
log "setup" && setup
log "run" && run || (log "cleanup" && cleanup && exit 1)
log "cleanup" && cleanup
