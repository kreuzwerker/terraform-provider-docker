resource "docker_compose" "test" {
  project_name   = "%s"
  remove_orphans = true
  env_files = [
    "%s/testAccDockerCompose.env",
  ]
  config_paths = [
    "%s/testAccDockerComposeProfiles.compose.yaml",
  ]
}