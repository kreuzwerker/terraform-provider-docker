terraform {
  required_providers {
    docker = {
      source = "kreuzwerker/docker"
    }
  }
}

# Rootless Podman: the socket of the user with the uid 1000.
# Use "unix:///run/podman/podman.sock" for rootful Podman.
provider "docker" {
  host = "unix:///run/user/1000/podman/podman.sock"
}

# Pulls the image
resource "docker_image" "nginx" {
  name = "docker.io/library/nginx:latest"
}

# Create a container
resource "docker_container" "nginx" {
  image = docker_image.nginx.image_id
  name  = "nginx"

  # Rootless Podman can only publish host ports starting with 1024 by default
  ports {
    internal = 80
    external = 8080
  }
}
