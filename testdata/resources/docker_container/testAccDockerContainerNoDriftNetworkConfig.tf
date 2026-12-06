resource "docker_image" "foo" {
  name         = "busybox:1.35.0"
  keep_locally = true
}

resource "docker_network" "one" {
  name = "tftest-nodrift-1"
  ipam_config {
    subnet  = "10.94.1.0/24"
    gateway = "10.94.1.1"
  }
}

resource "docker_network" "two" {
  name = "tftest-nodrift-2"
  ipam_config {
    subnet  = "10.94.2.0/24"
    gateway = "10.94.2.1"
  }
}

# a user-defined network as the network mode and another network with a static address
resource "docker_container" "mode" {
  name         = "tftest-nodrift-mode"
  image        = docker_image.foo.image_id
  command      = ["sleep", "600"]
  network_mode = docker_network.one.name

  networks_advanced {
    name         = docker_network.two.name
    aliases      = ["tftest-alias"]
    ipv4_address = "10.94.2.10"
  }
}

# published ports on a user-defined network
resource "docker_container" "ports" {
  name    = "tftest-nodrift-ports"
  image   = docker_image.foo.image_id
  command = ["sleep", "600"]

  ports {
    internal = 80
    external = 18080
  }

  ports {
    internal = 53
    external = 15353
    protocol = "udp"
    ip       = "127.0.0.1"
  }

  ports {
    internal = 8080
  }

  networks_advanced {
    name    = docker_network.one.name
    aliases = ["tftest-ports"]
  }
}

# the default network with all exposed ports published
resource "docker_container" "default" {
  name              = "tftest-nodrift-default"
  image             = docker_image.foo.image_id
  command           = ["sleep", "600"]
  publish_all_ports = true
}

resource "docker_container" "host" {
  name         = "tftest-nodrift-host"
  image        = docker_image.foo.image_id
  command      = ["sleep", "600"]
  network_mode = "host"
}

resource "docker_container" "none" {
  name         = "tftest-nodrift-none"
  image        = docker_image.foo.image_id
  command      = ["sleep", "600"]
  network_mode = "none"
}

# the network namespace of another container
resource "docker_container" "shared" {
  name         = "tftest-nodrift-shared"
  image        = docker_image.foo.image_id
  command      = ["sleep", "600"]
  network_mode = "container:${docker_container.ports.%s}"
}
