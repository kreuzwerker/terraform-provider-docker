// Package acctest contains helpers which are shared by the acceptance tests
// of the provider. It must not be imported by non-test code.
package acctest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	// ContainerCLIEnv is the environment variable which overrides the CLI the tests
	// shell out to, e.g. 'TEST_CONTAINER_CLI=podman' or 'TEST_CONTAINER_CLI=/usr/local/bin/docker'.
	ContainerCLIEnv = "TEST_CONTAINER_CLI"
	// DockerCLI is the name of the Docker CLI.
	DockerCLI = "docker"
	// PodmanCLI is the name of the Podman CLI.
	PodmanCLI = "podman"
)

// lookPath is replaced in the tests of this package.
var lookPath = exec.LookPath

// ContainerCLI returns the CLI the tests shell out to for everything
// which is not done with the API client. The precedence is:
//
//  1. the 'TEST_CONTAINER_CLI' environment variable
//  2. 'podman', if the engine is Podman and the Podman CLI is installed
//  3. 'docker', which also works with Podman as long as 'DOCKER_HOST' points to its socket
func ContainerCLI(isPodman bool) string {
	if cli := os.Getenv(ContainerCLIEnv); cli != "" {
		return cli
	}

	if isPodman {
		if _, err := lookPath(PodmanCLI); err == nil {
			return PodmanCLI
		}
	}

	return DockerCLI
}

// IsPodmanCLI returns true if the given CLI is the Podman CLI, e.g. 'podman',
// '/usr/bin/podman' or 'podman-remote'.
func IsPodmanCLI(cli string) bool {
	name := strings.ToLower(filepath.Base(cli))
	name = strings.TrimSuffix(name, ".exe")

	return name == PodmanCLI || strings.HasPrefix(name, PodmanCLI+"-")
}

// Command returns the command which runs the given CLI with the given arguments against
// the engine the provider is connected to. The host is the address of the engine as it
// is used by the provider, e.g. 'unix:///run/podman/podman.sock'.
//
// For Docker the command is exactly 'docker <args>'. For Podman the CLI is pointed
// to the engine of the provider, because the host may have been discovered by the
// provider without 'DOCKER_HOST' being set:
//
//   - the Podman CLI is run as a remote client of the host ('podman --remote --url <host> <args>'),
//     so it never works on the local storage of another user by accident
//   - the Docker CLI gets 'DOCKER_HOST=<host>' unless 'DOCKER_HOST' is already set
func Command(cli string, isPodman bool, host string, args ...string) *exec.Cmd {
	if IsPodmanCLI(cli) {
		if isRemoteHost(host) {
			args = append([]string{"--remote", "--url", host}, args...)
		}

		return exec.Command(cli, args...)
	}

	cmd := exec.Command(cli, args...)
	if isPodman && host != "" && os.Getenv("DOCKER_HOST") == "" {
		cmd.Env = append(os.Environ(), "DOCKER_HOST="+host)
	}

	return cmd
}

// isRemoteHost returns true if the Podman CLI is able to connect to the host as a remote client.
func isRemoteHost(host string) bool {
	return strings.HasPrefix(host, "unix://") || strings.HasPrefix(host, "tcp://")
}
