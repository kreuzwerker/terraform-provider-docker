package provider

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types"
)

const (
	// defaultDockerSocket is the socket the Docker daemon listens on by default.
	defaultDockerSocket = "/var/run/docker.sock"
	// defaultDockerPipeWindows is the named pipe the Docker daemon listens on by default on Windows.
	// The Podman machine listens on it as well, if it is not taken when the machine starts.
	defaultDockerPipeWindows = `\\.\pipe\docker_engine`
	// defaultPodmanPipeWindows is the named pipe the API of the default Podman machine is forwarded to on Windows.
	defaultPodmanPipeWindows = `\\.\pipe\podman-machine-default`
	// podmanEngineComponentName is the name of the component Podman reports
	// in the response of the Docker compatible '/version' endpoint.
	podmanEngineComponentName = "Podman Engine"
)

// EngineInfo describes the container engine which answers the API calls.
type EngineInfo struct {
	// IsPodman is true if the provider talks to the Docker compatible API of Podman.
	IsPodman bool
	// PodmanVersion is the version of the Podman engine, e.g. '5.7.0'. It is empty for Docker.
	PodmanVersion string
}

// engineInfoFromVersion derives the engine from the response of the '/version' endpoint.
// Podman announces itself with a component named 'Podman Engine', Docker with 'Engine'.
func engineInfoFromVersion(version types.Version) EngineInfo {
	for _, component := range version.Components {
		if component.Name == podmanEngineComponentName {
			return EngineInfo{
				IsPodman:      true,
				PodmanVersion: component.Version,
			}
		}
	}

	return EngineInfo{}
}

// setEngine caches the detected engine for all further lookups.
func (c *ProviderConfig) setEngine(engine EngineInfo) {
	c.engineMutex.Lock()
	defer c.engineMutex.Unlock()

	c.engine = &engine
}

// cachedEngine returns the engine if it was already detected.
func (c *ProviderConfig) cachedEngine() (EngineInfo, bool) {
	c.engineMutex.Lock()
	defer c.engineMutex.Unlock()

	if c.engine == nil {
		return EngineInfo{}, false
	}

	return *c.engine, true
}

// Engine returns the container engine the provider is connected to. The engine is detected
// once, either as part of the daemon check when the client is created or lazily on the first
// call, and is cached afterwards. A failed detection is not cached, so it is retried on the next call.
func (c *ProviderConfig) Engine(ctx context.Context) (EngineInfo, error) {
	if engine, ok := c.cachedEngine(); ok {
		return engine, nil
	}

	dockerClient, err := c.MakeClient(ctx, nil)
	if err != nil {
		return EngineInfo{}, err
	}

	// creating the client detects the engine unless the daemon check is disabled
	if engine, ok := c.cachedEngine(); ok {
		return engine, nil
	}

	version, err := dockerClient.ServerVersion(ctx)
	if err != nil {
		return EngineInfo{}, fmt.Errorf("error detecting the container engine: %w", err)
	}

	engine := engineInfoFromVersion(version)
	c.setEngine(engine)
	log.Printf("[DEBUG] Detected container engine. Podman: %t, Podman version: '%s'", engine.IsPodman, engine.PodmanVersion)

	return engine, nil
}

// IsPodman returns true if the provider is connected to Podman. If the engine
// cannot be detected, Docker is assumed, so the behaviour for Docker never changes.
func (c *ProviderConfig) IsPodman(ctx context.Context) bool {
	engine, err := c.Engine(ctx)
	if err != nil {
		log.Printf("[WARN] Could not detect the container engine, assuming Docker: %s", err)
		return false
	}

	return engine.IsPodman
}

// PodmanVersion returns the version of the Podman engine the provider is connected to.
// It is empty if the engine is Docker or cannot be detected.
func (c *ProviderConfig) PodmanVersion(ctx context.Context) string {
	engine, err := c.Engine(ctx)
	if err != nil {
		log.Printf("[WARN] Could not detect the container engine, assuming Docker: %s", err)
		return ""
	}

	return engine.PodmanVersion
}

// isPodman returns true if the provider meta is connected to Podman.
func isPodman(ctx context.Context, meta interface{}) bool {
	providerConfig, ok := meta.(*ProviderConfig)
	if !ok || providerConfig == nil {
		return false
	}

	return providerConfig.IsPodman(ctx)
}

// defaultHost returns the address of the daemon which is used if no 'host' is configured.
func defaultHost() string {
	if runtime.GOOS == "windows" {
		return discoverDefaultHost(os.Getenv, runtime.GOOS, defaultDockerPipeWindows, []string{defaultPodmanPipeWindows})
	}

	return discoverDefaultHost(os.Getenv, runtime.GOOS, defaultDockerSocket, podmanSocketCandidates(os.Getenv, os.Getuid()))
}

// podmanSocketCandidates returns the well-known locations of the Podman API socket in the
// order they are probed: the rootless socket of the current user first, the rootful one last.
func podmanSocketCandidates(getenv func(string) string, uid int) []string {
	candidates := make([]string, 0, 3)

	if runtimeDir := getenv("XDG_RUNTIME_DIR"); runtimeDir != "" {
		candidates = append(candidates, filepath.Join(runtimeDir, "podman", "podman.sock"))
	}
	if uid >= 0 {
		candidates = append(candidates, filepath.Join("/run/user", strconv.Itoa(uid), "podman", "podman.sock"))
	}
	candidates = append(candidates, "/run/podman/podman.sock")

	return candidates
}

// discoverDefaultHost determines the address of the daemon if no 'host' is configured.
// The precedence is:
//
//  1. the 'DOCKER_HOST' environment variable
//  2. the default socket of Docker, if it exists
//  3. the 'CONTAINER_HOST' environment variable of Podman
//  4. the first existing Podman socket
//
// On Windows the sockets are named pipes: the one of Docker and the one of the default Podman machine.
//
// If nothing is found the default socket of Docker is returned,
// so the behaviour and the error messages for Docker do not change.
func discoverDefaultHost(getenv func(string) string, goos string, dockerSocket string, podmanSockets []string) string {
	if v := getenv("DOCKER_HOST"); v != "" {
		return v
	}

	dockerExists, podmanExists := pathExists, isSocket
	if goos == "windows" {
		dockerExists, podmanExists = namedPipeExists, namedPipeExists
	}

	dockerHost := hostFromPath(goos, dockerSocket)
	if dockerExists(dockerSocket) {
		return dockerHost
	}

	if v := getenv("CONTAINER_HOST"); v != "" {
		log.Printf("[DEBUG] Docker socket %s does not exist, using CONTAINER_HOST %s", dockerSocket, v)
		return v
	}

	for _, podmanSocket := range podmanSockets {
		if podmanExists(podmanSocket) {
			log.Printf("[DEBUG] Docker socket %s does not exist, using Podman socket %s", dockerSocket, podmanSocket)
			return hostFromPath(goos, podmanSocket)
		}
	}

	return dockerHost
}

// hostFromPath returns the address of the daemon which listens on a unix socket or, on Windows,
// on a named pipe, e.g. 'npipe:////./pipe/docker_engine' for the pipe '\\.\pipe\docker_engine'.
func hostFromPath(goos string, path string) string {
	if goos == "windows" {
		return "npipe://" + strings.ReplaceAll(path, `\`, "/")
	}

	return "unix://" + path
}

// namedPipeExists returns true unless the named pipe is known to be missing. A pipe whose
// instances are all busy cannot be inspected, but it exists.
func namedPipeExists(path string) bool {
	_, err := os.Stat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// pathExists returns true if the path exists. Symlinks are followed, so a dangling
// symlink, e.g. the one of the 'podman-docker' package, does not count as existing.
func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// isSocket returns true if the path exists and is a unix socket.
func isSocket(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}

	return info.Mode()&os.ModeSocket != 0
}
