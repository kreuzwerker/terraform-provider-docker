resource "docker_network" "dualstack" {
  name = "tf-test-network-podman-dualstack"
  ipv6 = true
  ipam_config {
    subnet = "10.0.21.0/24"
  }
}

resource "docker_network" "ipv6_subnet" {
  name = "tf-test-network-podman-ipv6-subnet"
  ipam_config {
    subnet = "fd00:21::/64"
  }
}

resource "docker_network" "generated" {
  name = "tf-test-network-podman-generated"
}
