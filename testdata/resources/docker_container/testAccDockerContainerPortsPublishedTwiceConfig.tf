resource "docker_image" "foo" {
  name         = "busybox:1.35.0"
  keep_locally = true
}

# the ports are not listed in the order the engine reports them in and one of them is published twice
resource "docker_container" "foo" {
  name    = "tf-test"
  image   = docker_image.foo.image_id
  command = ["sleep", "600"]

  ports {
    internal = 81
    external = 18583
  }

  ports {
    internal = 80
    external = 18581
  }

  ports {
    internal = 80
    external = 18582
    ip       = "127.0.0.1"
  }
}
