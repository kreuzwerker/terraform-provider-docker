package provider

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/terraform-providers/terraform-provider-docker/internal/acctest"
)

// useFakeEngineForTestAccProvider replaces the "main" provider instance with a fresh
// one which is connected to the given fake engine for the duration of the test.
func useFakeEngineForTestAccProvider(t *testing.T, engine *fakeEngine) string {
	t.Helper()

	host := engine.providerConfig(false).DefaultConfig.Host
	t.Setenv("DOCKER_HOST", host)
	t.Setenv("DOCKER_CERT_PATH", "")
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv(acctest.ContainerCLIEnv, "")

	original := testAccProvider
	t.Cleanup(func() { testAccProvider = original })
	testAccProvider = New("dev")()

	return host
}

// newRecordingContainerCLI creates a fake container CLI which appends its arguments to
// a log and fails for every command line containing one of the given substrings.
func newRecordingContainerCLI(t *testing.T, failOn ...string) (cli string, calls func() []string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake container CLI is a shell script")
	}

	dir := t.TempDir()
	logFile := filepath.Join(dir, "calls.log")
	cli = filepath.Join(dir, "fake-container-cli")

	script := "#!/bin/sh\necho \"$*\" >> '" + logFile + "'\n"
	for _, pattern := range failOn {
		script += "case \"$*\" in *'" + pattern + "'*) exit 1;; esac\n"
	}
	if err := os.WriteFile(cli, []byte(script), 0o755); err != nil {
		t.Fatalf("failed to write the fake container CLI: %s", err)
	}

	return cli, func() []string {
		content, err := os.ReadFile(logFile)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			t.Fatalf("failed to read the calls of the fake container CLI: %s", err)
		}
		return strings.Split(strings.TrimSpace(string(content)), "\n")
	}
}

func TestTestAccIsPodman(t *testing.T) {
	t.Run("podman", func(t *testing.T) {
		useFakeEngineForTestAccProvider(t, newFakePodmanEngine(t))

		if !testAccIsPodman(t) {
			t.Fatal("expected Podman to be detected")
		}
	})

	t.Run("docker", func(t *testing.T) {
		useFakeEngineForTestAccProvider(t, newFakeDockerEngine(t))

		if testAccIsPodman(t) {
			t.Fatal("expected Docker to be detected")
		}
	})

	t.Run("configures the provider only once", func(t *testing.T) {
		engine := newFakePodmanEngine(t)
		useFakeEngineForTestAccProvider(t, engine)

		for i := 0; i < 3; i++ {
			if !testAccIsPodman(t) {
				t.Fatal("expected Podman to be detected")
			}
		}

		if calls := engine.versionCalls.Load(); calls != 1 {
			t.Fatalf("expected the engine to be detected once, got %d version calls", calls)
		}
	})
}

func TestSkipHelpersForPodman(t *testing.T) {
	cases := []struct {
		name                 string
		newEngine            func(*testing.T) *fakeEngine
		skipIfPodmanSkips    bool
		skipIfNotPodmanSkips bool
	}{
		{name: "podman", newEngine: newFakePodmanEngine, skipIfPodmanSkips: true},
		{name: "docker", newEngine: newFakeDockerEngine, skipIfNotPodmanSkips: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			useFakeEngineForTestAccProvider(t, tc.newEngine(t))

			// the helpers are run in sub tests, as they skip the test they are called from
			var completed, skipped bool
			t.Run("skipIfPodman", func(st *testing.T) {
				defer func() { skipped = st.Skipped() }()
				skipIfPodman(st, "the reason")
				completed = true
			})
			if skipped != tc.skipIfPodmanSkips || completed == tc.skipIfPodmanSkips {
				t.Errorf("skipIfPodman: skipped = %t, completed = %t, want skipped = %t", skipped, completed, tc.skipIfPodmanSkips)
			}

			completed, skipped = false, false
			t.Run("skipIfNotPodman", func(st *testing.T) {
				defer func() { skipped = st.Skipped() }()
				skipIfNotPodman(st)
				completed = true
			})
			if skipped != tc.skipIfNotPodmanSkips || completed == tc.skipIfNotPodmanSkips {
				t.Errorf("skipIfNotPodman: skipped = %t, completed = %t, want skipped = %t", skipped, completed, tc.skipIfNotPodmanSkips)
			}
		})
	}
}

func TestTestAccContainerCLI(t *testing.T) {
	t.Run("docker cli on docker is not touched", func(t *testing.T) {
		useFakeEngineForTestAccProvider(t, newFakeDockerEngine(t))

		cmd := testAccContainerCLI(t, "pull", "busybox")
		if want := []string{"docker", "pull", "busybox"}; !reflect.DeepEqual(cmd.Args, want) {
			t.Fatalf("args = %q, want %q", cmd.Args, want)
		}
		if cmd.Env != nil {
			t.Fatalf("expected the environment to be inherited, got %q", cmd.Env)
		}
	})

	t.Run("podman cli is pointed to the engine of the provider", func(t *testing.T) {
		host := useFakeEngineForTestAccProvider(t, newFakePodmanEngine(t))
		t.Setenv(acctest.ContainerCLIEnv, "podman")

		cmd := testAccContainerCLI(t, "pull", "busybox")
		if want := []string{"podman", "--remote", "--url", host, "pull", "busybox"}; !reflect.DeepEqual(cmd.Args, want) {
			t.Fatalf("args = %q, want %q", cmd.Args, want)
		}
	})

	t.Run("TEST_CONTAINER_CLI overrides the cli on podman", func(t *testing.T) {
		useFakeEngineForTestAccProvider(t, newFakePodmanEngine(t))
		t.Setenv(acctest.ContainerCLIEnv, "docker")

		cmd := testAccContainerCLI(t, "pull", "busybox")
		if want := []string{"docker", "pull", "busybox"}; !reflect.DeepEqual(cmd.Args, want) {
			t.Fatalf("args = %q, want %q", cmd.Args, want)
		}
	})

	t.Run("docker cli helper ignores TEST_CONTAINER_CLI", func(t *testing.T) {
		useFakeEngineForTestAccProvider(t, newFakePodmanEngine(t))
		t.Setenv(acctest.ContainerCLIEnv, "podman")

		cmd := testAccDockerCLI(t, "buildx", "rm", "foo")
		if want := []string{"docker", "buildx", "rm", "foo"}; !reflect.DeepEqual(cmd.Args, want) {
			t.Fatalf("args = %q, want %q", cmd.Args, want)
		}
	})
}

func TestTestAccPreCheck(t *testing.T) {
	const swarmInit = "swarm init --advertise-addr 127.0.0.1"

	t.Run("podman needs no swarm", func(t *testing.T) {
		// every swarm command fails, like it does on Podman
		cli, calls := newRecordingContainerCLI(t, "node", "swarm")
		useFakeEngineForTestAccProvider(t, newFakePodmanEngine(t))
		t.Setenv(acctest.ContainerCLIEnv, cli)

		testAccPreCheck(t)

		if want := []string{"version"}; !reflect.DeepEqual(calls(), want) {
			t.Fatalf("container CLI calls = %q, want %q", calls(), want)
		}
	})

	t.Run("docker with an active swarm", func(t *testing.T) {
		cli, calls := newRecordingContainerCLI(t)
		useFakeEngineForTestAccProvider(t, newFakeDockerEngine(t))
		t.Setenv(acctest.ContainerCLIEnv, cli)

		testAccPreCheck(t)

		if want := []string{"version", "node ls"}; !reflect.DeepEqual(calls(), want) {
			t.Fatalf("container CLI calls = %q, want %q", calls(), want)
		}
	})

	t.Run("docker initializes the swarm", func(t *testing.T) {
		cli, calls := newRecordingContainerCLI(t, "node ls")
		useFakeEngineForTestAccProvider(t, newFakeDockerEngine(t))
		t.Setenv(acctest.ContainerCLIEnv, cli)

		testAccPreCheck(t)

		if want := []string{"version", "node ls", swarmInit}; !reflect.DeepEqual(calls(), want) {
			t.Fatalf("container CLI calls = %q, want %q", calls(), want)
		}
	})
}
