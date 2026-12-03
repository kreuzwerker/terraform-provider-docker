package provider

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const (
	dockerVersionResponse = `{
		"Platform": {"Name": "Docker Engine - Community"},
		"Components": [
			{"Name": "Engine", "Version": "28.0.4", "Details": {"ApiVersion": "1.48", "MinAPIVersion": "1.24", "Os": "linux"}},
			{"Name": "containerd", "Version": "1.7.27", "Details": {"GitCommit": "05044ec0a9a75232cad458027ca83437aae3f4da"}},
			{"Name": "runc", "Version": "1.2.5", "Details": {"GitCommit": "v1.2.5-0-g59923ef"}}
		],
		"Version": "28.0.4",
		"ApiVersion": "1.48",
		"MinAPIVersion": "1.24",
		"Os": "linux",
		"Arch": "amd64"
	}`
	podmanVersionResponse = `{
		"Platform": {"Name": "linux/amd64/ubuntu-24.04"},
		"Components": [
			{"Name": "Podman Engine", "Version": "4.9.3", "Details": {"APIVersion": "4.9.3", "MinAPIVersion": "4.0.0", "Os": "linux"}},
			{"Name": "Conmon", "Version": "conmon version 2.1.10, commit: unknown", "Details": {"Package": "conmon_2.1.10+ds1-1build2_amd64"}},
			{"Name": "OCI Runtime (crun)", "Version": "crun version 1.14.1", "Details": {"Package": "crun_1.14.1-1_amd64"}}
		],
		"Version": "4.9.3",
		"ApiVersion": "1.41",
		"MinAPIVersion": "1.24",
		"Os": "linux",
		"Arch": "amd64"
	}`
)

// fakeEngine mimics the '_ping' and 'version' endpoints of a Docker or Podman daemon.
type fakeEngine struct {
	server         *httptest.Server
	versionCalls   atomic.Int32
	versionPaths   sync.Map
	versionStatus  atomic.Int32
	closedPings    atomic.Int32
	apiVersion     string
	serverHeader   string
	versionPayload string
}

func newFakeEngine(t *testing.T, apiVersion, serverHeader, versionPayload string) *fakeEngine {
	t.Helper()
	engine := &fakeEngine{
		apiVersion:     apiVersion,
		serverHeader:   serverHeader,
		versionPayload: versionPayload,
	}
	engine.versionStatus.Store(http.StatusOK)
	engine.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Api-Version", engine.apiVersion)
		w.Header().Set("Server", engine.serverHeader)

		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping") && engine.closedPings.Add(-1) >= 0:
			// like a service which shuts down: the connection is closed without an answer
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = conn.Close()
			}
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/version"):
			engine.versionCalls.Add(1)
			engine.versionPaths.Store(r.URL.Path, true)
			w.Header().Set("Content-Type", "application/json")
			status := int(engine.versionStatus.Load())
			w.WriteHeader(status)
			if status != http.StatusOK {
				_, _ = w.Write([]byte(`{"message":"` + http.StatusText(status) + `"}`))
				return
			}
			_, _ = w.Write([]byte(engine.versionPayload))
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"page not found"}`))
		}
	}))
	t.Cleanup(engine.server.Close)
	return engine
}

func newFakeDockerEngine(t *testing.T) *fakeEngine {
	t.Helper()
	return newFakeEngine(t, "1.48", "Docker/28.0.4 (linux)", dockerVersionResponse)
}

func newFakePodmanEngine(t *testing.T) *fakeEngine {
	t.Helper()
	return newFakeEngine(t, "1.41", "Libpod/4.9.3 (linux)", podmanVersionResponse)
}

func (e *fakeEngine) providerConfig(disableDaemonCheck bool) *ProviderConfig {
	return &ProviderConfig{
		DefaultConfig: &Config{
			Host:                     "tcp://" + strings.TrimPrefix(e.server.URL, "http://"),
			DisableDockerDaemonCheck: disableDaemonCheck,
		},
	}
}

func TestEngineDetection(t *testing.T) {
	testCases := []struct {
		name                  string
		newEngine             func(*testing.T) *fakeEngine
		disableDaemonCheck    bool
		expectedIsPodman      bool
		expectedPodmanVersion string
		expectedVersionPath   string
	}{
		{
			name:                "Should detect docker during the daemon check",
			newEngine:           newFakeDockerEngine,
			expectedVersionPath: "/v1.48/version",
		},
		{
			name:                "Should detect docker lazily if the daemon check is disabled",
			newEngine:           newFakeDockerEngine,
			disableDaemonCheck:  true,
			expectedVersionPath: "/v1.48/version",
		},
		{
			name:                  "Should detect podman during the daemon check",
			newEngine:             newFakePodmanEngine,
			expectedIsPodman:      true,
			expectedPodmanVersion: "4.9.3",
			expectedVersionPath:   "/v1.41/version",
		},
		{
			name:                  "Should detect podman lazily if the daemon check is disabled",
			newEngine:             newFakePodmanEngine,
			disableDaemonCheck:    true,
			expectedIsPodman:      true,
			expectedPodmanVersion: "4.9.3",
			expectedVersionPath:   "/v1.41/version",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			engine := tc.newEngine(t)
			providerConfig := engine.providerConfig(tc.disableDaemonCheck)

			if _, err := providerConfig.MakeClient(ctx, nil); err != nil {
				t.Fatalf("Expected no error creating the client, got %s", err)
			}

			expectedCalls := int32(1)
			if tc.disableDaemonCheck {
				// nothing must be requested before the engine is asked for
				expectedCalls = 0
			}
			if actual := engine.versionCalls.Load(); actual != expectedCalls {
				t.Fatalf("Expected %d version calls after creating the client, got %d", expectedCalls, actual)
			}

			// the engine must be detected once and served from the cache afterwards
			for i := 0; i < 3; i++ {
				if actual := isPodman(ctx, providerConfig); actual != tc.expectedIsPodman {
					t.Fatalf("Expected isPodman to be %t, got %t", tc.expectedIsPodman, actual)
				}
				if actual := providerConfig.PodmanVersion(ctx); actual != tc.expectedPodmanVersion {
					t.Fatalf("Expected podman version '%s', got '%s'", tc.expectedPodmanVersion, actual)
				}
			}
			if actual := engine.versionCalls.Load(); actual != 1 {
				t.Fatalf("Expected exactly 1 version call, got %d", actual)
			}

			// the api version must be negotiated down to what the engine supports
			if _, ok := engine.versionPaths.Load(tc.expectedVersionPath); !ok {
				var paths []string
				engine.versionPaths.Range(func(key, _ interface{}) bool {
					paths = append(paths, key.(string))
					return true
				})
				t.Fatalf("Expected the version to be requested at %s, got %v", tc.expectedVersionPath, paths)
			}
		})
	}
}

func TestMakeClientPingsAgainAfterClosedConnection(t *testing.T) {
	ctx := context.Background()

	// a socket activated Podman service which shuts down closes the connection once, the next one is answered
	engine := newFakePodmanEngine(t)
	engine.closedPings.Store(1)
	providerConfig := engine.providerConfig(false)
	if _, err := providerConfig.MakeClient(ctx, nil); err != nil {
		t.Fatalf("Expected no error creating the client after one closed connection, got %s", err)
	}
	if !isPodman(ctx, providerConfig) {
		t.Fatalf("Expected the engine to be detected as Podman")
	}

	// a server which keeps closing the connection is still reported
	engine = newFakePodmanEngine(t)
	engine.closedPings.Store(2)
	_, err := engine.providerConfig(false).MakeClient(ctx, nil)
	if err == nil || !strings.Contains(err.Error(), "Error pinging Docker server") {
		t.Fatalf("Expected the ping error for a server which closes every connection, got %v", err)
	}
}

func TestEngineDetectionToleratesErrors(t *testing.T) {
	for _, disableDaemonCheck := range []bool{false, true} {
		name := "Should assume docker and retry if the version endpoint fails"
		if disableDaemonCheck {
			name += " with disabled daemon check"
		}

		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			engine := newFakePodmanEngine(t)
			engine.versionStatus.Store(http.StatusInternalServerError)
			providerConfig := engine.providerConfig(disableDaemonCheck)

			if _, err := providerConfig.MakeClient(ctx, nil); err != nil {
				t.Fatalf("Expected no error creating the client, got %s", err)
			}
			if isPodman(ctx, providerConfig) {
				t.Fatalf("Expected isPodman to be false if the engine cannot be detected")
			}
			if actual := providerConfig.PodmanVersion(ctx); actual != "" {
				t.Fatalf("Expected an empty podman version, got '%s'", actual)
			}
			if _, err := providerConfig.Engine(ctx); err == nil {
				t.Fatalf("Expected an error detecting the engine, got none")
			}

			// a failed detection must not be cached
			engine.versionStatus.Store(http.StatusOK)
			if !isPodman(ctx, providerConfig) {
				t.Fatalf("Expected isPodman to be true once the version endpoint works")
			}
			if actual := providerConfig.PodmanVersion(ctx); actual != "4.9.3" {
				t.Fatalf("Expected podman version '4.9.3', got '%s'", actual)
			}
		})
	}

	t.Run("Should assume docker if the daemon is not reachable", func(t *testing.T) {
		providerConfig := &ProviderConfig{
			DefaultConfig: &Config{
				Host: "unix://" + filepath.Join(t.TempDir(), "missing.sock"),
			},
		}
		if isPodman(context.Background(), providerConfig) {
			t.Fatalf("Expected isPodman to be false if the daemon is not reachable")
		}
	})

	t.Run("Should assume docker if the meta is not a provider config", func(t *testing.T) {
		var nilConfig *ProviderConfig
		for _, meta := range []interface{}{nil, "meta", nilConfig} {
			if isPodman(context.Background(), meta) {
				t.Fatalf("Expected isPodman to be false for meta %#v", meta)
			}
		}
	})
}

func TestEngineDetectionConcurrent(t *testing.T) {
	ctx := context.Background()
	engine := newFakePodmanEngine(t)
	providerConfig := engine.providerConfig(true)

	var wg sync.WaitGroup
	var failures atomic.Int32
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !isPodman(ctx, providerConfig) {
				failures.Add(1)
			}
		}()
	}
	wg.Wait()

	if actual := failures.Load(); actual != 0 {
		t.Fatalf("Expected all concurrent lookups to detect podman, %d did not", actual)
	}
}

func TestPodmanSocketCandidates(t *testing.T) {
	testCases := []struct {
		name     string
		env      map[string]string
		uid      int
		expected []string
	}{
		{
			name: "Should probe the runtime dir, the user socket and the rootful socket in order",
			env:  map[string]string{"XDG_RUNTIME_DIR": "/tmp/runtime-dir"},
			uid:  1000,
			expected: []string{
				"/tmp/runtime-dir/podman/podman.sock",
				"/run/user/1000/podman/podman.sock",
				"/run/podman/podman.sock",
			},
		},
		{
			name: "Should skip the runtime dir if XDG_RUNTIME_DIR is unset",
			uid:  0,
			expected: []string{
				"/run/user/0/podman/podman.sock",
				"/run/podman/podman.sock",
			},
		},
		{
			name: "Should skip the user socket if the uid is unknown",
			uid:  -1,
			expected: []string{
				"/run/podman/podman.sock",
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			actual := podmanSocketCandidates(func(key string) string { return tc.env[key] }, tc.uid)
			if !reflect.DeepEqual(actual, tc.expected) {
				t.Fatalf("Expected %v, got %v", tc.expected, actual)
			}
		})
	}
}

// listenOnSocket creates a unix socket at the given path, which is removed when the test ends.
func listenOnSocket(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("Could not create socket directory: %s", err)
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("Could not listen on socket %s: %s", path, err)
	}
	t.Cleanup(func() {
		listener.Close() // nolint:errcheck
	})
}

func TestDiscoverDefaultHost(t *testing.T) {
	const (
		dockerSocket   = "docker.sock"
		runtimeSocket  = "runtime/podman/podman.sock"
		userSocket     = "user/podman/podman.sock"
		rootfulSocket  = "rootful/podman/podman.sock"
		danglingSocket = "dangling.sock"
	)

	testCases := []struct {
		name string
		// sockets which exist, relative to the temp dir
		sockets []string
		// regular files which exist, relative to the temp dir
		files []string
		// dockerSocket is the default docker socket, relative to the temp dir
		dockerSocket string
		env          map[string]string
		goos         string
		// expected is the expected host, 'npipe://%s/<path>' and 'unix://%s/<path>'
		// stand for the address of the given path in the temp dir
		expected string
	}{
		{
			name:     "Should use DOCKER_HOST first",
			sockets:  []string{dockerSocket, runtimeSocket, userSocket, rootfulSocket},
			env:      map[string]string{"DOCKER_HOST": "tcp://docker:2375", "CONTAINER_HOST": "tcp://podman:8080"},
			expected: "tcp://docker:2375",
		},
		{
			name:     "Should use DOCKER_HOST first on windows",
			sockets:  []string{dockerSocket, rootfulSocket},
			env:      map[string]string{"DOCKER_HOST": "tcp://docker:2375"},
			goos:     "windows",
			expected: "tcp://docker:2375",
		},
		{
			name:     "Should use the named pipe of docker on windows if it exists",
			sockets:  []string{dockerSocket, rootfulSocket},
			env:      map[string]string{"CONTAINER_HOST": "tcp://podman:8080"},
			goos:     "windows",
			expected: "npipe://%s/docker.sock",
		},
		{
			name:     "Should use CONTAINER_HOST on windows if the named pipe of docker does not exist",
			sockets:  []string{rootfulSocket},
			env:      map[string]string{"CONTAINER_HOST": "tcp://podman:8080"},
			goos:     "windows",
			expected: "tcp://podman:8080",
		},
		{
			name:     "Should use the named pipe of podman on windows if the one of docker does not exist",
			sockets:  []string{rootfulSocket},
			goos:     "windows",
			expected: "npipe://%s/rootful/podman/podman.sock",
		},
		{
			name:     "Should fall back to the named pipe of docker on windows if nothing exists",
			goos:     "windows",
			expected: "npipe://%s/docker.sock",
		},
		{
			name:     "Should use the docker socket if it exists",
			sockets:  []string{dockerSocket, runtimeSocket, userSocket, rootfulSocket},
			env:      map[string]string{"CONTAINER_HOST": "tcp://podman:8080"},
			expected: "unix://%s/docker.sock",
		},
		{
			name:     "Should use CONTAINER_HOST if the docker socket does not exist",
			sockets:  []string{runtimeSocket, userSocket, rootfulSocket},
			env:      map[string]string{"CONTAINER_HOST": "tcp://podman:8080"},
			expected: "tcp://podman:8080",
		},
		{
			name:     "Should use the podman socket in the runtime dir if the docker socket does not exist",
			sockets:  []string{runtimeSocket, userSocket, rootfulSocket},
			expected: "unix://%s/runtime/podman/podman.sock",
		},
		{
			name:     "Should use the podman socket of the user if there is none in the runtime dir",
			sockets:  []string{userSocket, rootfulSocket},
			expected: "unix://%s/user/podman/podman.sock",
		},
		{
			name:     "Should use the rootful podman socket if there is no rootless one",
			sockets:  []string{rootfulSocket},
			expected: "unix://%s/rootful/podman/podman.sock",
		},
		{
			name:     "Should skip podman socket paths which are not a socket",
			sockets:  []string{rootfulSocket},
			files:    []string{runtimeSocket, userSocket},
			expected: "unix://%s/rootful/podman/podman.sock",
		},
		{
			name:         "Should use a podman socket if the docker socket is a dangling symlink",
			sockets:      []string{userSocket},
			dockerSocket: danglingSocket,
			expected:     "unix://%s/user/podman/podman.sock",
		},
		{
			name:     "Should fall back to the docker socket if nothing exists",
			expected: "unix://%s/docker.sock",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// unix socket paths are limited to ~100 characters, so t.TempDir() is too long
			dir, err := os.MkdirTemp("", "tfpd")
			if err != nil {
				t.Fatalf("Could not create temp dir: %s", err)
			}
			t.Cleanup(func() {
				os.RemoveAll(dir) // nolint:errcheck
			})

			for _, socket := range tc.sockets {
				listenOnSocket(t, filepath.Join(dir, socket))
			}
			for _, file := range tc.files {
				path := filepath.Join(dir, file)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatalf("Could not create directory: %s", err)
				}
				if err := os.WriteFile(path, []byte("not a socket"), 0o600); err != nil {
					t.Fatalf("Could not create file: %s", err)
				}
			}
			if err := os.Symlink(filepath.Join(dir, "missing.sock"), filepath.Join(dir, danglingSocket)); err != nil {
				t.Fatalf("Could not create symlink: %s", err)
			}

			defaultSocket := tc.dockerSocket
			if defaultSocket == "" {
				defaultSocket = dockerSocket
			}
			goos := tc.goos
			if goos == "" {
				goos = "linux"
			}
			podmanSockets := []string{
				filepath.Join(dir, runtimeSocket),
				filepath.Join(dir, userSocket),
				filepath.Join(dir, rootfulSocket),
			}

			actual := discoverDefaultHost(func(key string) string { return tc.env[key] }, goos, filepath.Join(dir, defaultSocket), podmanSockets)

			expected := tc.expected
			if _, socket, found := strings.Cut(tc.expected, "://%s/"); found {
				if tc.dockerSocket != "" {
					socket = strings.Replace(socket, dockerSocket, tc.dockerSocket, 1)
				}
				// the separators of the path depend on the platform the test runs on
				expected = hostFromPath(goos, filepath.Join(dir, socket))
			}
			if actual != expected {
				t.Fatalf("Expected %s, got %s", expected, actual)
			}
		})
	}
}

func TestHostFromPath(t *testing.T) {
	testCases := []struct {
		name     string
		goos     string
		path     string
		expected string
	}{
		{
			name:     "Should return a unix socket address",
			goos:     "linux",
			path:     "/var/run/docker.sock",
			expected: "unix:///var/run/docker.sock",
		},
		{
			name:     "Should return the address of the named pipe of docker on windows",
			goos:     "windows",
			path:     defaultDockerPipeWindows,
			expected: "npipe:////./pipe/docker_engine",
		},
		{
			name:     "Should return the address of the named pipe of podman on windows",
			goos:     "windows",
			path:     defaultPodmanPipeWindows,
			expected: "npipe:////./pipe/podman-machine-default",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if actual := hostFromPath(tc.goos, tc.path); actual != tc.expected {
				t.Fatalf("Expected %s, got %s", tc.expected, actual)
			}
		})
	}
}

func TestDefaultHost(t *testing.T) {
	t.Run("Should use DOCKER_HOST from the environment", func(t *testing.T) {
		t.Setenv("DOCKER_HOST", "tcp://docker:2375")
		t.Setenv("CONTAINER_HOST", "tcp://podman:8080")

		if actual := defaultHost(); actual != "tcp://docker:2375" {
			t.Fatalf("Expected tcp://docker:2375, got %s", actual)
		}

		host, err := New("dev")().Schema["host"].DefaultFunc()
		if err != nil {
			t.Fatalf("Expected no error, got %s", err)
		}
		if host != "tcp://docker:2375" {
			t.Fatalf("Expected the provider default to be tcp://docker:2375, got %s", host)
		}
	})
}
