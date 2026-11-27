resource "docker_image" "test" {
  name = "tftest-image-legacy-unsupported:1.0"
  build {
    context            = "%s"
    use_legacy_builder = true

    %s
  }
}
