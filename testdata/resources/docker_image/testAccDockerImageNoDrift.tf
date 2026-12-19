resource "docker_image" "short" {
  name          = "busybox:1.34.0"
  pull_triggers = ["%s"]
}

resource "docker_image" "qualified" {
  name         = "docker.io/library/alpine:3.16.0"
  force_remove = true
}

resource "docker_image" "built" {
  name = "tftest-image-nodrift:1.0"
  build {
    context            = "%s"
    use_legacy_builder = true
  }
  triggers = {
    version = "%s"
  }
}

data "docker_image" "short" {
  name = docker_image.short.name
}

data "docker_image" "built" {
  name = docker_image.built.name
}
