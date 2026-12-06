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
  case "$(basename "$1" .exe)" in
    podman|podman-*) return 0;;
    *)               return 1;;
  esac
}

# Returns 0 if the scripts run on Windows, i.e. in Git Bash or MSYS2
is_windows() {
  case "$(uname -s)" in
    MINGW*|MSYS*|CYGWIN*) return 0;;
    *)                    return 1;;
  esac
}

if is_windows; then
  # The CLI is a native program, which does not know the paths of the shell like '/c/Users'.
  # The shell must not rewrite arguments like '-v <dir>:/auth' or '-subj /C=US' as paths
  # either, so the scripts use the Windows notation of the paths, e.g. 'C:/Users'.
  export MSYS_NO_PATHCONV=1
  export MSYS2_ARG_CONV_EXCL='*'
  HOME="$(cygpath -m "${HOME}")"
  pwd() {
    command pwd -W
  }
fi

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
# On Windows the engine runs in the Podman machine, so it is a file of the machine.
podman_registries_conf() {
  local conf="registries.conf.d/99-tftest-registries.conf"
  if is_windows; then
    # shellcheck disable=SC2016 # the command is expanded in the machine
    podman machine ssh 'if [ "$(id -u)" = "0" ]; then echo "/etc/containers/'"${conf}"'"; else echo "${HOME}/.config/containers/'"${conf}"'"; fi' < /dev/null | tr -d '\r'
  elif [ "$(id -u)" = "0" ]; then
    echo "/etc/containers/${conf}"
  else
    echo "${HOME}/.config/containers/${conf}"
  fi
}

# Writes the drop-in from stdin
podman_registries_conf_write() {
  local conf
  conf="$(podman_registries_conf)"
  if is_windows; then
    podman machine ssh "mkdir -p '$(dirname "${conf}")' && cat > '${conf}'"
  else
    mkdir -p "$(dirname "${conf}")"
    cat > "${conf}"
  fi
  echo "### marked the test registries as insecure in ${conf} ###"
}

# Removes the drop-in
podman_registries_conf_remove() {
  local conf
  conf="$(podman_registries_conf)"
  if is_windows; then
    podman machine ssh "rm -f '${conf}'" < /dev/null
  else
    rm -f "${conf}"
  fi
}

echo "### using container CLI '${CONTAINER_CLI}' (Podman engine: ${ENGINE_IS_PODMAN}) ###"
