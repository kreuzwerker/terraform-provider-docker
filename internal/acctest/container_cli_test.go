package acctest

import (
	"errors"
	"os"
	"reflect"
	"testing"
)

func stubLookPath(t *testing.T, installed ...string) {
	t.Helper()
	original := lookPath
	t.Cleanup(func() { lookPath = original })

	lookPath = func(file string) (string, error) {
		for _, name := range installed {
			if name == file {
				return "/usr/bin/" + file, nil
			}
		}
		return "", errors.New("executable file not found in $PATH")
	}
}

func TestContainerCLI(t *testing.T) {
	cases := []struct {
		name      string
		env       string
		isPodman  bool
		installed []string
		want      string
	}{
		{name: "docker engine uses the docker cli", installed: []string{"docker", "podman"}, want: "docker"},
		{name: "docker engine without any cli still asks for docker", want: "docker"},
		{name: "podman engine prefers the podman cli", isPodman: true, installed: []string{"docker", "podman"}, want: "podman"},
		{name: "podman engine with only the podman cli", isPodman: true, installed: []string{"podman"}, want: "podman"},
		{name: "podman engine falls back to the docker cli", isPodman: true, installed: []string{"docker"}, want: "docker"},
		{name: "podman engine without any cli falls back to docker", isPodman: true, want: "docker"},
		{name: "env overrides docker engine", env: "nerdctl", installed: []string{"docker", "podman"}, want: "nerdctl"},
		{name: "env overrides podman engine", env: "docker", isPodman: true, installed: []string{"docker", "podman"}, want: "docker"},
		{name: "env may be a path which is not looked up", env: "/opt/bin/podman-remote", isPodman: true, want: "/opt/bin/podman-remote"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(ContainerCLIEnv, tc.env)
			stubLookPath(t, tc.installed...)

			if got := ContainerCLI(tc.isPodman); got != tc.want {
				t.Fatalf("ContainerCLI(%t) = %q, want %q", tc.isPodman, got, tc.want)
			}
		})
	}
}

func TestIsPodmanCLI(t *testing.T) {
	cases := map[string]bool{
		"podman":                 true,
		"/usr/bin/podman":        true,
		"podman-remote":          true,
		"/opt/bin/podman-remote": true,
		"Podman.exe":             true,
		"docker":                 false,
		"/usr/local/bin/docker":  false,
		"nerdctl":                false,
		"podmanish":              false,
		"/opt/podman/bin/docker": false,
		"":                       false,
	}

	for cli, want := range cases {
		if got := IsPodmanCLI(cli); got != want {
			t.Errorf("IsPodmanCLI(%q) = %t, want %t", cli, got, want)
		}
	}
}

func TestCommand(t *testing.T) {
	const podmanSocket = "unix:///run/podman/podman.sock"

	cases := []struct {
		name       string
		cli        string
		isPodman   bool
		host       string
		dockerHost string
		wantArgs   []string
		// wantDockerHost is the value of DOCKER_HOST the command must add to its
		// environment, empty if the environment of the test process must be inherited.
		wantDockerHost string
	}{
		{
			name:     "docker cli on docker is not touched",
			cli:      "docker",
			host:     "unix:///var/run/docker.sock",
			wantArgs: []string{"docker", "pull", "busybox"},
		},
		{
			name:       "docker cli on docker keeps the DOCKER_HOST of the caller",
			cli:        "docker",
			host:       "tcp://127.0.0.1:2375",
			dockerHost: "tcp://127.0.0.1:2375",
			wantArgs:   []string{"docker", "pull", "busybox"},
		},
		{
			name:           "docker cli on podman is pointed to the discovered socket",
			cli:            "docker",
			isPodman:       true,
			host:           podmanSocket,
			wantArgs:       []string{"docker", "pull", "busybox"},
			wantDockerHost: podmanSocket,
		},
		{
			name:       "docker cli on podman keeps the DOCKER_HOST of the caller",
			cli:        "docker",
			isPodman:   true,
			host:       podmanSocket,
			dockerHost: "unix:///somewhere/else.sock",
			wantArgs:   []string{"docker", "pull", "busybox"},
		},
		{
			name:     "docker cli on podman without a known host",
			cli:      "docker",
			isPodman: true,
			wantArgs: []string{"docker", "pull", "busybox"},
		},
		{
			name:     "podman cli is a remote client of the unix socket",
			cli:      "podman",
			isPodman: true,
			host:     podmanSocket,
			wantArgs: []string{"podman", "--remote", "--url", podmanSocket, "pull", "busybox"},
		},
		{
			name:     "podman cli is a remote client of the tcp host",
			cli:      "/usr/bin/podman",
			isPodman: true,
			host:     "tcp://127.0.0.1:8080",
			wantArgs: []string{"/usr/bin/podman", "--remote", "--url", "tcp://127.0.0.1:8080", "pull", "busybox"},
		},
		{
			name:     "podman cli stays local for hosts it cannot connect to",
			cli:      "podman",
			isPodman: true,
			host:     "npipe:////./pipe/docker_engine",
			wantArgs: []string{"podman", "pull", "busybox"},
		},
		{
			name:     "podman cli stays local without a known host",
			cli:      "podman",
			isPodman: true,
			wantArgs: []string{"podman", "pull", "busybox"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DOCKER_HOST", tc.dockerHost)

			cmd := Command(tc.cli, tc.isPodman, tc.host, "pull", "busybox")

			if !reflect.DeepEqual(cmd.Args, tc.wantArgs) {
				t.Fatalf("args = %q, want %q", cmd.Args, tc.wantArgs)
			}

			if tc.wantDockerHost == "" {
				if cmd.Env != nil {
					t.Fatalf("expected the environment to be inherited, got %d explicit variables", len(cmd.Env))
				}
				return
			}

			if len(cmd.Env) != len(os.Environ())+1 {
				t.Fatalf("expected the inherited environment plus DOCKER_HOST, got %d variables", len(cmd.Env))
			}
			if got := cmd.Env[len(cmd.Env)-1]; got != "DOCKER_HOST="+tc.wantDockerHost {
				t.Fatalf("last environment variable = %q, want DOCKER_HOST=%s", got, tc.wantDockerHost)
			}
		})
	}
}

func TestCommandDoesNotModifyArguments(t *testing.T) {
	args := make([]string, 2, 8)
	args[0], args[1] = "pull", "busybox"

	_ = Command("podman", true, "unix:///run/podman/podman.sock", args...)

	if !reflect.DeepEqual(args, []string{"pull", "busybox"}) {
		t.Fatalf("arguments of the caller were modified: %q", args)
	}
}
