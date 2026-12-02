resource "docker_image" "foo" {
  name         = "busybox:1.35.0"
  keep_locally = true
}

resource "docker_container" "foo" {
  name    = "tftest-nodrift-host-directory"
  image   = docker_image.foo.image_id
  command = ["sleep", "600"]

  mounts {
    type   = "bind"
    source = "%s"
    target = "/mnt/bind"
  }

  volumes {
    host_path      = "%s"
    container_path = "/vol/host"
    read_only      = true
  }
}
