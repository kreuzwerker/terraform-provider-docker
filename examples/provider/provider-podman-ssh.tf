# The remote machine needs a `docker` command which forwards to Podman,
# e.g. from the `podman-docker` package, and an enabled Podman socket for the user.
provider "docker" {
  host     = "ssh://user@remote-host:22"
  ssh_opts = ["-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null"]
}
