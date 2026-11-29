resource "docker_compose" "test" {
  project_name = "%s"
  wait         = true
  wait_timeout = "5s"
  config_paths = [
    "%s/testAccDockerComposeNeverHealthy.compose.yaml",
  ]
}