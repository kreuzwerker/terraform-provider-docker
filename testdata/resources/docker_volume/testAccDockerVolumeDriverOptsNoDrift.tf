resource "docker_volume" "foo" {
  name = "testAccDockerVolume_driverOptsNoDrift"

  driver = "local"
  driver_opts = {
    type   = "tmpfs"
    device = "tmpfs"
    o      = "size=10m,uid=1000,gid=1000"
  }

  labels {
    label = "com.docker.compose.volume"
    value = "foo"
  }
}
