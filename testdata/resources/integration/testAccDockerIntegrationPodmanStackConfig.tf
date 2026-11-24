# A stack in the spelling of Podman: a network option with its Podman name, a subnet
# without a gateway, a fully qualified image name which is used instead of the image ID
# and a sidecar in the network namespace of another container.

resource "docker_network" "pod" {
  name = "tftest-podstack-network"

  options = {
    mtu = "1400"
  }

  ipam_config {
    subnet = "10.95.3.0/24"
  }
}

resource "docker_volume" "data" {
  name = "tftest-podstack-data"
}

resource "docker_image" "busybox" {
  name         = "docker.io/library/busybox:1.35.0"
  keep_locally = true
}

resource "docker_container" "main" {
  name    = "tftest-podstack-main"
  image   = docker_image.busybox.name
  command = ["sh", "-c", "echo ready > /data/state && exec httpd -f -p 8080 -h /data"]

  networks_advanced {
    name    = docker_network.pod.name
    aliases = ["main"]
  }

  volumes {
    volume_name    = docker_volume.data.name
    container_path = "/data"
  }
}

resource "docker_container" "sidecar" {
  name         = "tftest-podstack-sidecar"
  image        = docker_image.busybox.name
  command      = ["sleep", "600"]
  network_mode = "container:${docker_container.main.name}"

  volumes {
    volume_name    = docker_volume.data.name
    container_path = "/data"
    read_only      = true
  }
}
