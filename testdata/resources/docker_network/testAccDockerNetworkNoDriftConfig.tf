resource "docker_network" "foo" {
  name = "tf-test-network-no-drift"

  driver   = "bridge"
  internal = true

  options = {
    "com.docker.network.driver.mtu" = "1400"
  }

  ipam_config {
    subnet   = "10.0.20.0/24"
    gateway  = "10.0.20.1"
    ip_range = "10.0.20.128/25"
    aux_address = {
      host1 = "10.0.20.5"
    }
  }

  labels {
    label = "com.docker.compose.network"
    value = "foo"
  }
}
