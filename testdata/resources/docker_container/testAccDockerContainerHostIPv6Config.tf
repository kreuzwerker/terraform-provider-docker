resource "docker_image" "foo" {
  name         = "busybox:1.35.0"
  keep_locally = true
}

resource "docker_container" "foo" {
  name    = "tf-test"
  image   = docker_image.foo.image_id
  command = ["sleep", "600"]

  host {
    host = "testhost"
    ip   = "10.0.1.0"
  }

  host {
    host = "testhost6"
    ip   = "fd00::7"
  }
}
