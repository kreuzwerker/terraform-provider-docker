resource "docker_compose" "test" {
  project_name = "%s"
  config_paths = [
    "%s/testAccDockerComposeStartFails.compose.yaml",
  ]
}