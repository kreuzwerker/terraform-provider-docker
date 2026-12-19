#!/bin/bash
set -e

# resolves the container CLI ('docker' or 'podman') and the container engine
. "$(pwd)/scripts/testacc_engine.sh"

# Logs in to a private registry of the tests
function registry_login() {
  if [ "${ENGINE_IS_PODMAN}" != "true" ]; then
    container_cli login -u testuser -p testpwd "$1"
    return
  fi
  # 'docker login' is verified by Podman without the insecure registries configuration,
  # so the Podman CLI stores the credentials where 'docker login' would store them
  local podman_cli="podman"
  if is_podman_cli "${CONTAINER_CLI}"; then
    podman_cli="${CONTAINER_CLI}"
  fi
  mkdir -p "$(dirname "${REGISTRY_AUTH_FILE}")"
  "${podman_cli}" login --tls-verify=false --authfile "${REGISTRY_AUTH_FILE}" -u testuser -p testpwd "$1"
}

# Builds an image of the test service: build_image <main file path>
function build_image() {
  if [ "${ENGINE_IS_PODMAN}" = "true" ] && ! is_podman_cli "${CONTAINER_CLI}"; then
    # the builder of buildx for Podman is a container, which has to load the image into the engine
    container_cli buildx build --load -t tftest-service --build-arg MAIN_FILE_PATH="$1" "$(pwd)"/scripts/testing -f "$(pwd)"/scripts/testing/Dockerfile
  else
    container_cli build -t tftest-service --build-arg MAIN_FILE_PATH="$1" "$(pwd)"/scripts/testing -f "$(pwd)"/scripts/testing/Dockerfile
  fi
}

# Pushes an image to a registry of the tests
function push_image() {
  if is_podman_cli "${CONTAINER_CLI}"; then
    container_cli push --tls-verify=false --authfile "${REGISTRY_AUTH_FILE}" "$1"
  else
    container_cli push "$1"
  fi
}

if [ "${ENGINE_IS_PODMAN}" = "true" ]; then
  REGISTRY_AUTH_FILE="${DOCKER_CONFIG:-${HOME}/.docker}/config.json"
  podman_registries_conf_write <<EOF
# Created by scripts/testacc_setup.sh of terraform-provider-docker, removed by scripts/testacc_cleanup.sh
[[registry]]
location = "127.0.0.1:15000"
insecure = true

[[registry]]
location = "127.0.0.1:15001"
insecure = true

[[registry]]
location = "127.0.0.1:15002"
insecure = true
EOF
  echo "### restart the Podman API service if it was started before and does not stop when it is idle ###"
fi

function b64() {
  case "$(uname -o)" in
    GNU/Linux*) base64 -w 0 "$1";;
    Linux*)     base64 -w 0 "$1";;
    Darwin*)    base64 -i "$1";;
    Msys*)      base64 -w 0 "$1";;
    *)          exit 1;; #bail out, complaining loudly
  esac
}
echo -n "foo" > "$(pwd)/scripts/testing/testingFile"
b64 $(pwd)/scripts/testing/testingFile > "$(pwd)/scripts/testing/testingFile.base64"

# Create self signed certs
mkdir -p "$(pwd)"/scripts/testing/certs
openssl req \
  -newkey rsa:2048 \
  -nodes \
  -x509 \
  -days 365 \
  -subj "/C=US/ST=Denial/L=Springfield/O=Dis/CN=127.0.0.1" \
  -keyout "$(pwd)"/scripts/testing/certs/registry_auth.key \
  -out "$(pwd)"/scripts/testing/certs/registry_auth.crt
# Create auth
mkdir -p "$(pwd)"/scripts/testing/auth
# Start registry
# the registries run without SELinux label separation to read the bind mounted files on hosts which enforce SELinux
# pinned to 2.7.0 due to https://github.com/docker/docker.github.io/issues/11060
container_cli run --rm --entrypoint htpasswd docker.io/library/registry:2.7.0 -Bbn testuser testpwd > "$(pwd)"/scripts/testing/auth/htpasswd
container_cli run -d -p 15000:5000 --rm --name private_registry --security-opt label=disable \
  -v "$(pwd)"/scripts/testing/auth:/auth \
  -e "REGISTRY_AUTH=htpasswd" \
  -e "REGISTRY_AUTH_HTPASSWD_REALM=Registry Realm" \
  -e "REGISTRY_AUTH_HTPASSWD_PATH=/auth/htpasswd" \
  -v "$(pwd)"/scripts/testing/certs:/certs \
  -e "REGISTRY_HTTP_TLS_CERTIFICATE=/certs/registry_auth.crt" \
  -e "REGISTRY_HTTP_TLS_KEY=/certs/registry_auth.key" \
  -e "REGISTRY_STORAGE_DELETE_ENABLED=true" \
  docker.io/library/registry:2.7.0

container_cli run -d -p 15001:5000 --rm --name http_private_registry --security-opt label=disable \
  -v "$(pwd)"/scripts/testing/auth:/auth \
  -e "REGISTRY_AUTH=htpasswd" \
  -e "REGISTRY_AUTH_HTPASSWD_REALM=Registry Realm" \
  -e "REGISTRY_AUTH_HTPASSWD_PATH=/auth/htpasswd" \
  -e "REGISTRY_STORAGE_DELETE_ENABLED=true" \
  docker.io/library/registry:2.7.0

container_cli run -d -p 15002:5000 --rm --name no_auth_registry --security-opt label=disable \
   -v "$(pwd)"/scripts/testing/certs:/certs \
  -e "REGISTRY_HTTP_TLS_CERTIFICATE=/certs/registry_auth.crt" \
  -e "REGISTRY_HTTP_TLS_KEY=/certs/registry_auth.key" \
  docker.io/library/registry:2.7.0

# wait a bit for travis...
sleep 5
# Login to private registry
registry_login 127.0.0.1:15000
registry_login 127.0.0.1:15001
# Build private images
for i in $(seq 1 3); do 
  build_image v${i}/main.go
  container_cli tag tftest-service 127.0.0.1:15000/tftest-service:v${i}
  push_image 127.0.0.1:15000/tftest-service:v${i}
  container_cli tag tftest-service 127.0.0.1:15000/tftest-service
  push_image 127.0.0.1:15000/tftest-service

  container_cli tag tftest-service 127.0.0.1:15001/tftest-service:v${i}
  push_image 127.0.0.1:15001/tftest-service:v${i}
  container_cli tag tftest-service 127.0.0.1:15001/tftest-service
  push_image 127.0.0.1:15001/tftest-service

  container_cli tag tftest-service 127.0.0.1:15002/tftest-service:v${i}
  push_image 127.0.0.1:15002/tftest-service:v${i}
  container_cli tag tftest-service 127.0.0.1:15002/tftest-service
  push_image 127.0.0.1:15002/tftest-service
done
# Remove images from host machine before starting the tests
for i in $(container_cli images -aq 127.0.0.1:15000/tftest-service | sort -u); do container_cli rmi -f "$i"; done
