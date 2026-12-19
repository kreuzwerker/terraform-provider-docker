package provider

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path"
	"runtime"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/client"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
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

// setEngine caches the detected engine of a daemon for all further lookups.
func (c *ProviderConfig) setEngine(configHash uint64, engine EngineInfo) {
	c.engines.Store(configHash, engine)
}

// cachedEngine returns the engine of a daemon if it was already detected.
func (c *ProviderConfig) cachedEngine(configHash uint64) (EngineInfo, bool) {
	engine, ok := c.engines.Load(configHash)
	if !ok {
		return EngineInfo{}, false
	}

	return engine.(EngineInfo), true
}

// Engine returns the container engine the provider is connected to. The engine is detected
// once, either as part of the daemon check when the client is created or lazily on the first
// call, and is cached afterwards. A failed detection is not cached, so it is retried on the next call.
func (c *ProviderConfig) Engine(ctx context.Context) (EngineInfo, error) {
	return c.engineOf(ctx, *c.DefaultConfig)
}

// engineOf returns the container engine behind a connection, which is the one of the
// provider or the one of a daemon block. See Engine.
func (c *ProviderConfig) engineOf(ctx context.Context, config Config) (EngineInfo, error) {
	configHash := config.Hash()
	if engine, ok := c.cachedEngine(configHash); ok {
		return engine, nil
	}

	if config.Host == "" {
		// the host of a daemon block which is only known after apply
		return EngineInfo{}, errors.New("the host of the daemon is not known yet")
	}

	dockerClient, err := c.makeClient(ctx, config)
	if err != nil {
		return EngineInfo{}, err
	}

	// creating the client detects the engine unless the daemon check is disabled
	if engine, ok := c.cachedEngine(configHash); ok {
		return engine, nil
	}

	version, err := dockerClient.ServerVersion(ctx)
	if err != nil {
		return EngineInfo{}, fmt.Errorf("error detecting the container engine: %w", err)
	}

	engine := engineInfoFromVersion(version)
	c.setEngine(configHash, engine)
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

// daemonSettings is what a resource is read from to find the daemon it lives on:
// a *schema.ResourceData, a *schema.ResourceDiff, or nil for the daemon of the provider.
type daemonSettings interface {
	GetOk(key string) (interface{}, bool)
}

// daemonConfig returns the connection for a resource like resolveConfig, during the plan as well.
func (c *ProviderConfig) daemonConfig(d daemonSettings) (Config, error) {
	switch v := d.(type) {
	case *schema.ResourceData:
		return c.resolveConfig(v)
	case *schema.ResourceDiff:
		if v == nil {
			break
		}
		if raw, ok := v.GetOk(daemonKey); ok {
			if blocks := raw.([]interface{}); len(blocks) > 0 && blocks[0] != nil {
				return c.blockConfig(blocks[0].(map[string]interface{}))
			}
		}
	}

	return c.blockConfig(nil)
}

// daemonClient returns the Docker client for a resource like MakeClient, during the plan as well.
func (c *ProviderConfig) daemonClient(ctx context.Context, d daemonSettings) (*client.Client, error) {
	config, err := c.daemonConfig(d)
	if err != nil {
		return nil, err
	}

	return c.makeClient(ctx, config)
}

// daemonEngine returns the container engine of the daemon a resource lives on: the one of
// its daemon block when set, the one of the provider otherwise. If the engine cannot be
// detected, Docker is assumed, so the behaviour for Docker never changes.
func daemonEngine(ctx context.Context, d daemonSettings, meta interface{}) EngineInfo {
	providerConfig, ok := meta.(*ProviderConfig)
	if !ok || providerConfig == nil {
		return EngineInfo{}
	}

	config, err := providerConfig.daemonConfig(d)
	if err == nil {
		var engine EngineInfo
		if engine, err = providerConfig.engineOf(ctx, config); err == nil {
			return engine
		}
	}
	log.Printf("[WARN] Could not detect the container engine, assuming Docker: %s", err)

	return EngineInfo{}
}

// isPodman returns true if the daemon a resource lives on is Podman.
func isPodman(ctx context.Context, d daemonSettings, meta interface{}) bool {
	return daemonEngine(ctx, d, meta).IsPodman
}

// podmanVersion returns the version of Podman if the daemon a resource lives on is Podman.
// It is empty if the engine is Docker or cannot be detected.
func podmanVersion(ctx context.Context, d daemonSettings, meta interface{}) string {
	return daemonEngine(ctx, d, meta).PodmanVersion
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
		candidates = append(candidates, path.Join(runtimeDir, "podman", "podman.sock"))
	}
	if uid >= 0 {
		candidates = append(candidates, path.Join("/run/user", strconv.Itoa(uid), "podman", "podman.sock"))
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
