resource "docker_image" "test" {
  name = "tftest-image-legacy-secrets:1.0"
  build {
    context            = "%s"
    use_legacy_builder = true

    secrets {
      id  = "TEST_SECRET_ENV"
      env = "PATH"
    }
  }
}
