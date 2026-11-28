resource "docker_image" "foo" {
  name         = "nginx:latest"
  keep_locally = true
}

# the image exposes the port 80, which is published next to the configured port
resource "docker_container" "foo" {
  name              = "tf-test"
  image             = docker_image.foo.image_id
  publish_all_ports = true

  ports {
    internal = 8080
    external = 18584
  }
}
