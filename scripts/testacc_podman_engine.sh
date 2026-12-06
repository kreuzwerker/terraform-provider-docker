#!/bin/bash
# Starts and stops the Podman API service for the acceptance test scripts.
# It is sourced by testacc_podman_setup.sh, testacc_podman_full.sh and
# testacc_podman_cleanup.sh and provides
#
#   DOCKER_HOST             the socket of the Podman API service, exported for the
#                           scripts and the tests. A given 'unix://' value is kept,
#                           otherwise it is the default socket of the user: rootless
#                           for a regular user and rootful for root
#   podman_service_start    starts the service unless it listens already
#   podman_service_restart  restarts the service, so it reads its configuration again
#   podman_service_stop     stops the service if podman_service_start started it
#
# On Windows the service runs in the Podman machine, which forwards it to a named pipe.
# DOCKER_HOST is that pipe, e.g. 'npipe:////./pipe/podman-machine-default', a given
# 'npipe://' value is kept. The machine is started and stopped instead of the service.

# Remembers how the service was started ('systemd' or 'pid <pid>'), so only that is stopped
PODMAN_SERVICE_STATE_FILE="$(pwd)/scripts/testing/podman-service.state"
PODMAN_SERVICE_LOG_FILE="$(pwd)/scripts/testing/podman-service.log"

if ! command -v podman > /dev/null 2>&1; then
  echo "### the Podman CLI is required to run the acceptance tests against Podman ###" >&2
  exit 1
fi

# Returns 0 if the Podman API service runs in the Podman machine of Windows
podman_is_windows_machine() {
  case "$(uname -s)" in
    MINGW*|MSYS*|CYGWIN*) return 0;;
    *)                    return 1;;
  esac
}

if podman_is_windows_machine; then
  case "${DOCKER_HOST:-}" in
    npipe://*) ;;
    "")
      # the named pipe of the default machine, e.g. \\.\pipe\podman-machine-default
      PODMAN_MACHINE_PIPE="$(podman machine inspect --format '{{.ConnectionInfo.PodmanPipe.Path}}' | tr -d '\r' | tr '\\' '/')"
      if [ -z "${PODMAN_MACHINE_PIPE}" ]; then
        echo "### there is no Podman machine, create it with 'podman machine init' ###" >&2
        exit 1
      fi
      export DOCKER_HOST="npipe://${PODMAN_MACHINE_PIPE}"
      ;;
    *) echo "### DOCKER_HOST has to be a named pipe of the Podman machine or unset, but is '${DOCKER_HOST}' ###" >&2; exit 1;;
  esac
else
  # The default socket of the user, e.g. /run/user/1000/podman/podman.sock or /run/podman/podman.sock
  PODMAN_DEFAULT_SOCKET="$(podman info --format '{{.Host.RemoteSocket.Path}}')"
  PODMAN_DEFAULT_SOCKET="${PODMAN_DEFAULT_SOCKET#unix://}"

  case "${DOCKER_HOST:-}" in
    unix://*) ;;
    "")       export DOCKER_HOST="unix://${PODMAN_DEFAULT_SOCKET}";;
    *)        echo "### DOCKER_HOST has to be a unix socket of Podman or unset, but is '${DOCKER_HOST}' ###" >&2; exit 1;;
  esac
  PODMAN_SOCKET="${DOCKER_HOST#unix://}"
fi

# Runs systemctl for the system manager as root and for the user manager otherwise
podman_systemctl() {
  if [ "$(id -u)" = "0" ]; then
    systemctl "$@"
  else
    systemctl --user "$@"
  fi
}

# Returns 0 if the socket is the one of the systemd unit 'podman.socket' and systemd is usable
podman_socket_is_systemd() {
  [ "${PODMAN_SOCKET}" = "${PODMAN_DEFAULT_SOCKET}" ] \
    && command -v systemctl > /dev/null 2>&1 \
    && podman_systemctl cat podman.socket > /dev/null 2>&1
}

# Returns 0 if the Podman API service answers on the socket. Only the exit code tells:
# newer versions of the CLI print the version of the client without the service as well.
podman_service_is_up() {
  if podman_is_windows_machine; then
    # the Podman CLI connects to the machine by default
    podman version > /dev/null 2>&1
  else
    podman --remote --url "${DOCKER_HOST}" version > /dev/null 2>&1
  fi
}

# Waits until the Podman API service answers: podman_service_wait <seconds>
podman_service_wait() {
  for _ in $(seq 1 "$1"); do
    if podman_service_is_up; then
      return 0
    fi
    sleep 1
  done
  podman_service_is_up
}

podman_service_start() {
  if podman_service_is_up; then
    echo "### Podman API service already listens on ${DOCKER_HOST} ###"
    return 0
  fi

  if podman_is_windows_machine; then
    echo "machine" > "${PODMAN_SERVICE_STATE_FILE}"
    if ! podman machine start || ! podman_service_wait 30; then
      echo "### Podman machine did not start ###" >&2
      podman_service_stop
      return 1
    fi
    echo "### started the Podman machine, Podman API service listens on ${DOCKER_HOST} ###"
    return 0
  fi

  # socket activation by systemd is preferred
  if podman_socket_is_systemd && podman_systemctl start podman.socket 2> /dev/null && podman_service_wait 10; then
    echo "systemd" > "${PODMAN_SERVICE_STATE_FILE}"
    echo "### started podman.socket, Podman API service listens on ${DOCKER_HOST} ###"
    return 0
  fi

  # without systemd the service runs in the background until it is stopped by the cleanup
  mkdir -p "$(dirname "${PODMAN_SOCKET}")"
  setsid nohup podman system service --time=0 "${DOCKER_HOST}" > "${PODMAN_SERVICE_LOG_FILE}" 2>&1 < /dev/null &
  echo "pid $!" > "${PODMAN_SERVICE_STATE_FILE}"
  if ! podman_service_wait 30; then
    echo "### Podman API service did not start on ${DOCKER_HOST} ###" >&2
    cat "${PODMAN_SERVICE_LOG_FILE}" >&2
    podman_service_stop
    return 1
  fi
  echo "### started Podman API service (pid $!) on ${DOCKER_HOST} ###"
}

podman_service_stop() {
  local state=""
  if [ -f "${PODMAN_SERVICE_STATE_FILE}" ]; then
    state="$(cat "${PODMAN_SERVICE_STATE_FILE}")"
  fi
  case "${state}" in
    systemd)
      podman_systemctl stop podman.socket podman.service || true
      echo "### stopped podman.socket ###"
      ;;
    "pid "*)
      # the pid of a stale state file may belong to another process by now
      if ps -o args= -p "${state#pid }" 2> /dev/null | grep -q "podman system service"; then
        # the service is the leader of its own process group
        kill -- "-${state#pid }" 2> /dev/null || kill "${state#pid }" 2> /dev/null || true
        rm -f "${PODMAN_SOCKET}"
        echo "### stopped Podman API service (${state}) ###"
      fi
      ;;
    machine)
      podman machine stop || true
      echo "### stopped the Podman machine ###"
      ;;
    *)
      echo "### Podman API service was not started by the tests, it keeps running ###"
      ;;
  esac
  rm -f "${PODMAN_SERVICE_STATE_FILE}" "${PODMAN_SERVICE_LOG_FILE}"
}

# Running containers are not affected by a restart of the service
podman_service_restart() {
  local state=""
  if [ -f "${PODMAN_SERVICE_STATE_FILE}" ]; then
    state="$(cat "${PODMAN_SERVICE_STATE_FILE}")"
  fi
  case "${state}" in
    "pid "*)
      podman_service_stop
      podman_service_start
      return $?
      ;;
  esac
  if podman_is_windows_machine; then
    # the service of the machine is activated by its socket as well
    # shellcheck disable=SC2016 # the command is expanded in the machine
    podman machine ssh 'if [ "$(id -u)" = "0" ]; then systemctl stop podman.service; else systemctl --user stop podman.service; fi' < /dev/null
    podman_service_wait 10 || return 1
    echo "### restarted Podman API service of the Podman machine ###"
    return 0
  fi
  if podman_socket_is_systemd && podman_systemctl is-active --quiet podman.socket; then
    # the socket stays open and starts the service again with the next connection
    podman_systemctl stop podman.service
    podman_service_wait 10 || return 1
    echo "### restarted Podman API service on ${DOCKER_HOST} ###"
    return 0
  fi
  echo "### Podman API service on ${DOCKER_HOST} is not managed by the tests or systemd, restart it to apply the insecure registries configuration ###"
}
