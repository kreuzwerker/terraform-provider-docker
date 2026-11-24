#!/bin/bash
set -e

# resolves the container CLI ('docker' or 'podman') and the container engine
. "$(pwd)/scripts/testacc_engine.sh"

for p in $(container_cli container ls -f 'name=private_registry' -q); do container_cli stop $p; done
for p in $(container_cli container ls -f 'name=no_auth_registry' -q); do container_cli stop $p; done
echo "### stopped private registry ###"

rm -f "$(pwd)/scripts/testing/testingFile"
rm -f "$(pwd)/scripts/testing/testingFile.base64"
rm -f "$(pwd)"/scripts/testing/auth/htpasswd
rm -f "$(pwd)"/scripts/testing/certs/registry_auth.*
echo "### removed auth and certs ###"

if [ "${ENGINE_IS_PODMAN}" = "true" ]; then
  rm -f "$(podman_registries_conf)"
  echo "### removed insecure registries configuration ###"
fi

for resource in "container" "volume"; do
  for r in $(container_cli $resource ls -f 'name=tftest-' -q); do container_cli $resource rm -f "$r"; done
  echo "### removed $resource ###"
done

for resource in "config" "secret" "network"; do
  # Podman does not support Docker Swarm configs
  if [ "$resource" = "config" ] && [ "${ENGINE_IS_PODMAN}" = "true" ]; then
    continue
  fi
  for r in $(container_cli $resource ls -f 'name=tftest-' -q); do container_cli $resource rm "$r"; done
  echo "### removed $resource ###"
done

for i in $(container_cli images -aq 127.0.0.1:15000/tftest-service | sort -u); do container_cli rmi -f "$i"; done
echo "### removed service images ###"
