package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"

	"github.com/docker/cli/cli/config/configfile"
	"github.com/docker/docker/api/types/registry"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
)

func init() {
	// Set descriptions to support markdown syntax, this will be used in document generation
	// and the language server.
	schema.DescriptionKind = schema.StringMarkdown

	// Customize the content of descriptions when output. For example you can add defaults on
	// to the exported descriptions if present.
	// schema.SchemaDescriptionBuilder = func(s *schema.Schema) string {
	// 	desc := s.Description
	// 	if s.Default != nil {
	// 		desc += fmt.Sprintf(" Defaults to `%v`.", s.Default)
	// 	}
	// 	return strings.TrimSpace(desc)
	// }
}

// New creates the Docker provider
func New(version string) func() *schema.Provider {
	return func() *schema.Provider {
		p := &schema.Provider{
			Schema: map[string]*schema.Schema{
				"host": {
					Type:     schema.TypeString,
					Required: true,
					DefaultFunc: func() (interface{}, error) {
						return defaultHost(), nil
					},
					Description: "The address of the Docker daemon or the Podman API service. Can also be set via `DOCKER_HOST` environment variable. Defaults to `unix:///var/run/docker.sock`, or `npipe:////./pipe/docker_engine` on Windows. If the socket of Docker is not found, the socket of Podman is used.",
				},
				"context": {
					Type:        schema.TypeString,
					Optional:    true,
					DefaultFunc: schema.EnvDefaultFunc("DOCKER_CONTEXT", ""),
					Description: "The name of the Docker context to use. Can also be set via `DOCKER_CONTEXT` environment variable. Overrides the `host` if set.",
				},
				"ssh_opts": {
					Type:     schema.TypeList,
					Optional: true,
					Elem:     &schema.Schema{Type: schema.TypeString},
					DefaultFunc: func() (interface{}, error) {
						if v := os.Getenv("DOCKER_SSH_OPTS"); v != "" {
							return strings.Fields(v), nil
						}

						return nil, nil
					},
					Description: "Additional SSH option flags to be appended when using `ssh://` protocol",
				},
				"ca_material": {
					Type:        schema.TypeString,
					Optional:    true,
					DefaultFunc: schema.EnvDefaultFunc("DOCKER_CA_MATERIAL", ""),
					Description: "PEM-encoded content of Docker host CA certificate",
				},
				"cert_material": {
					Type:        schema.TypeString,
					Optional:    true,
					DefaultFunc: schema.EnvDefaultFunc("DOCKER_CERT_MATERIAL", ""),
					Description: "PEM-encoded content of Docker client certificate",
				},
				"key_material": {
					Type:        schema.TypeString,
					Optional:    true,
					DefaultFunc: schema.EnvDefaultFunc("DOCKER_KEY_MATERIAL", ""),
					Description: "PEM-encoded content of Docker client private key",
				},

				"cert_path": {
					Type:        schema.TypeString,
					Optional:    true,
					DefaultFunc: schema.EnvDefaultFunc("DOCKER_CERT_PATH", ""),
					Description: "Path to directory with Docker TLS config",
				},

				"registry_auth": registryAuthSchema(true),
				"disable_docker_daemon_check": {
					Type:        schema.TypeBool,
					Optional:    true,
					Default:     false,
					Description: "If set to `true`, the provider will not check if the Docker daemon is running. This is useful for resources/data_sourcess that do not require a running Docker daemon, such as the data source `docker_registry_image`.",
				},
			},

			ResourcesMap: map[string]*schema.Resource{
				"docker_container":      withDaemon(resourceDockerContainer()),
				"docker_image":          withDaemon(resourceDockerImage()),
				"docker_registry_image": withDaemon(resourceDockerRegistryImage()),
				"docker_network":        withDaemon(resourceDockerNetwork()),
				"docker_volume":         withDaemon(resourceDockerVolume()),
				"docker_config":         withDaemon(resourceDockerConfig()),
				"docker_secret":         withDaemon(resourceDockerSecret()),
				"docker_service":        withDaemon(resourceDockerService()),
				"docker_plugin":         withDaemon(resourceDockerPlugin()),
				"docker_tag":            withDaemon(resourceDockerTag()),
				"docker_buildx_builder": withDaemon(resourceDockerBuildxBuilder()),
			},

			DataSourcesMap: map[string]*schema.Resource{
				"docker_registry_image":           dataSourceDockerRegistryImage(),
				"docker_network":                  withDaemonDataSource(dataSourceDockerNetwork()),
				"docker_plugin":                   withDaemonDataSource(dataSourceDockerPlugin()),
				"docker_image":                    withDaemonDataSource(dataSourceDockerImage()),
				"docker_logs":                     withDaemonDataSource(dataSourceDockerLogs()),
				"docker_registry_image_manifests": dataSourceDockerRegistryImageManifests(),
			},
		}

		p.ConfigureContextFunc = configure(version, p)

		return p
	}
}

func configure(version string, p *schema.Provider) func(context.Context, *schema.ResourceData) (interface{}, diag.Diagnostics) {
	return func(ctx context.Context, d *schema.ResourceData) (interface{}, diag.Diagnostics) {
		var host string
		if contextName := d.Get("context").(string); contextName != "" {
			usr, err := user.Current()
			if err != nil {
				return nil, diag.Errorf("Could not determine current user. We don't know what the homedir is to look for docker contexts: %v", err)
			}
			log.Printf("[DEBUG] Homedir %s", usr.HomeDir)
			contextHost, err := getContextHost(contextName, usr.HomeDir)
			if err != nil {
				return nil, diag.Errorf("Error loading Docker context '%s': %s", contextName, err)
			}
			host = contextHost
		} else {
			host = d.Get("host").(string)
		}

		SSHOptsI := d.Get("ssh_opts").([]interface{})
		SSHOpts := make([]string, len(SSHOptsI))
		for i, s := range SSHOptsI {
			SSHOpts[i] = s.(string)
		}

		defaultConfig := Config{
			Host:                     host,
			SSHOpts:                  SSHOpts,
			Ca:                       d.Get("ca_material").(string),
			Cert:                     d.Get("cert_material").(string),
			Key:                      d.Get("key_material").(string),
			CertPath:                 d.Get("cert_path").(string),
			DisableDockerDaemonCheck: d.Get("disable_docker_daemon_check").(bool),
		}

		authConfigs := &AuthConfigs{}

		var err error

		if v, ok := d.GetOk("registry_auth"); ok {
			authConfigs, err = providerSetToRegistryAuth(v.(*schema.Set))
			if err != nil {
				return nil, diag.Errorf("Error loading registry auth config: %s", err)
			}
		}

		providerConfig := ProviderConfig{
			DefaultConfig:  &defaultConfig,
			DefaultContext: d.Get("context").(string),
			Hosts:          make(map[string]*schema.ResourceData),
			clientCache:    sync.Map{},
			AuthConfigs:    authConfigs,
		}

		return &providerConfig, nil
	}
}

func getContextHost(contextName string, homedir string) (string, error) {
	contextsDir := fmt.Sprintf("%s/.docker/contexts/meta", homedir)
	files, err := os.ReadDir(contextsDir)
	if err != nil {
		return "", fmt.Errorf("could not read contexts directory: %v", err)
	}

	for _, file := range files {
		metaFilePath := fmt.Sprintf("%s/%s/meta.json", contextsDir, file.Name())
		metaFile, err := os.Open(metaFilePath)
		if err != nil {
			log.Printf("[DEBUG] Skipping file %s due to error: %v", metaFilePath, err)
			continue
		}

		var meta struct {
			Name      string `json:"Name"`
			Endpoints map[string]struct {
				Host string `json:"Host"`
			} `json:"Endpoints"`
		}
		err = json.NewDecoder(metaFile).Decode(&meta)
		// Ensure the file is closed immediately after reading
		metaFile.Close() // nolint:errcheck
		if err != nil {
			log.Printf("[DEBUG] Skipping file %s due to JSON parsing error: %v", metaFilePath, err)
			continue
		}

		if meta.Name == contextName {
			if endpoint, ok := meta.Endpoints["docker"]; ok {
				return endpoint.Host, nil
			}
		}
	}

	return "", fmt.Errorf("context '%s' not found", contextName)
}

// AuthConfigs represents authentication options to use for the
// PushImage method accommodating the new X-Registry-Config header
type AuthConfigs struct {
	Configs map[string]registry.AuthConfig `json:"configs"`
}

// defaultRegistryAuthConfigFile returns the default of 'config_file' of a registry_auth block.
func defaultRegistryAuthConfigFile() string {
	if v := os.Getenv("DOCKER_CONFIG"); v != "" {
		// Docker CLI expects DOCKER_CONFIG to be a directory containing config.json
		// Check if it's a directory and append config.json if needed
		info, err := os.Stat(v)
		if err == nil && info.IsDir() {
			return filepath.Join(v, "config.json")
		}
		// If it's a file or doesn't exist, use it as-is for backwards compatibility
		return v
	}
	return "~/.docker/config.json"
}

// Take the given registry_auth schemas and return a map of registry auth configurations
func providerSetToRegistryAuth(authList *schema.Set) (*AuthConfigs, error) {
	return registryAuthListToAuthConfigs(authList.List())
}

// registryAuthListToAuthConfigs takes the registry_auth blocks, each one as a map of its
// attributes, and returns a map of registry auth configurations. It is shared by the SDK
// and the Plugin Framework provider.
func registryAuthListToAuthConfigs(authList []interface{}) (*AuthConfigs, error) {
	authConfigs := AuthConfigs{
		Configs: make(map[string]registry.AuthConfig),
	}

	for _, auth := range authList {
		authConfig := registry.AuthConfig{}
		address := auth.(map[string]interface{})["address"].(string)
		authConfig.ServerAddress = canonicalizeRegistryAddress(address)
		registryHostname := convertToHostname(authConfig.ServerAddress)

		username, ok := auth.(map[string]interface{})["username"].(string)
		password := auth.(map[string]interface{})["password"].(string)

		// If auth is disabled, set the auth config to any user/password combination
		// See https://github.com/kreuzwerker/terraform-provider-docker/issues/470 for more information
		if auth.(map[string]interface{})["auth_disabled"].(bool) {
			log.Printf("[DEBUG] Auth disabled for registry %s", registryHostname)
			username = "username"
			password = "password"
		}

		// For each registry_auth block, generate an AuthConfiguration using either
		// username/password or the given config file
		if ok && username != "" {
			log.Println("[DEBUG] Using username for registry auths:", username)

			if isECRRepositoryURL(registryHostname) {
				password = normalizeECRPasswordForDockerCLIUsage(password)
			}
			authConfig.Username = username
			authConfig.Password = password

			// Note: check for config_file_content first because config_file has a default which would be used
			// nevertheless config_file_content is set or not. The default has to be kept to check for the
			// environment variable and to be backwards compatible
		} else if configFileContent, ok := auth.(map[string]interface{})["config_file_content"].(string); ok && configFileContent != "" {
			log.Println("[DEBUG] Parsing file content for registry auths:", configFileContent)
			r := strings.NewReader(configFileContent)

			c, err := loadConfigFile(r)
			if err != nil {
				return nil, fmt.Errorf("Error parsing docker registry config json: %v", err)
			}
			authFileConfig, err := getAuthConfigFromConfigFile(c, registryHostname)
			if err != nil {
				return nil, fmt.Errorf("couldn't find registry config for '%s' in file content", registryHostname)
			}
			authConfig.Username = authFileConfig.Username
			authConfig.Password = authFileConfig.Password

			// As last step we check if a config file path is given
		} else if configFile, ok := auth.(map[string]interface{})["config_file"].(string); ok && configFile != "" {
			filePath := configFile
			log.Println("[DEBUG] Parsing file for registry auths:", filePath)

			// We manually expand the path and do not use the 'pathexpand' interpolation function
			// because in the default of this variable we refer to '~/.docker/config.json'
			if strings.HasPrefix(filePath, "~/") {
				usr, err := user.Current()
				if err != nil {
					return nil, err
				}
				filePath = strings.Replace(filePath, "~", usr.HomeDir, 1)
			}
			r, err := os.Open(filePath)
			if err != nil {
				return nil, fmt.Errorf("could not open config file from filePath: %s. Error: %v", filePath, err)
			}
			c, err := loadConfigFile(r)
			r.Close() // nolint:errcheck
			if err != nil {
				return nil, fmt.Errorf("could not read and load config file: %v", err)
			}
			authFileConfig, err := getAuthConfigFromConfigFile(c, registryHostname)
			if err != nil {
				return nil, fmt.Errorf("could not get auth config (the credentialhelper did not work or was not found): %v", err)
			}
			authConfig.Username = authFileConfig.Username
			authConfig.Password = authFileConfig.Password
		}

		authConfigs.Configs[registryHostname] = authConfig
	}

	return &authConfigs, nil
}

func loadConfigFile(configData io.Reader) (*configfile.ConfigFile, error) {
	configFile := configfile.New("")
	if err := configFile.LoadFromReader(configData); err != nil {
		return nil, err
	}
	return configFile, nil
}

func isDockerHubRegistryHostname(registryHostname string) bool {
	for _, dockerHubHostname := range dockerHubRegistryHostnames() {
		if registryHostname == dockerHubHostname {
			return true
		}
	}

	return false
}

func dockerHubRegistryHostnames() []string {
	return []string{
		"registry-1.docker.io",
		"index.docker.io",
		"docker.io",
		"registry.hub.docker.com",
	}
}

func getDockerHubAuthConfigFromMap(authConfigs map[string]registry.AuthConfig) (registry.AuthConfig, bool) {
	for _, dockerHubHostname := range dockerHubRegistryHostnames() {
		if authConfig, ok := authConfigs[dockerHubHostname]; ok {
			return authConfig, true
		}
	}

	return registry.AuthConfig{}, false
}

func getAuthConfigFromConfigFile(c *configfile.ConfigFile, registryHostname string) (registry.AuthConfig, error) {
	if isDockerHubRegistryHostname(registryHostname) {
		preferredDockerHubKeys := []string{
			"https://index.docker.io/v1/",
			"registry-1.docker.io",
			"index.docker.io",
			"docker.io",
			"registry.hub.docker.com",
		}

		for _, key := range preferredDockerHubKeys {
			if dockerHubAuthConfig, ok := c.AuthConfigs[key]; ok {
				return registry.AuthConfig{
					Username: dockerHubAuthConfig.Username,
					Password: dockerHubAuthConfig.Password,
				}, nil
			}
		}
	}

	authFileConfig, err := c.GetAuthConfig(registryHostname)
	if err != nil {
		return registry.AuthConfig{}, err
	}

	return registry.AuthConfig{
		Username: authFileConfig.Username,
		Password: authFileConfig.Password,
	}, nil
}

// ConvertToHostname converts a registry url which has http|https prepended
// to just an hostname.
// Copied from github.com/docker/docker/registry.ConvertToHostname to reduce dependencies.
func convertToHostname(url string) string {
	stripped := url
	// DevSkim: ignore DS137138
	if strings.HasPrefix(url, "http://") {
		// DevSkim: ignore DS137138
		stripped = strings.TrimPrefix(url, "http://")
	} else if strings.HasPrefix(url, "https://") {
		stripped = strings.TrimPrefix(url, "https://")
	}

	nameParts := strings.SplitN(stripped, "/", 2)

	return nameParts[0]
}

// registryAuthSchema is the registry_auth block shared by the provider and the
// daemon block. The daemon block takes no environment defaults: when it is
// set, nothing comes from the provider or its environment.
func registryAuthSchema(envDefaults bool) *schema.Schema {
	envDefault := func(f schema.SchemaDefaultFunc) schema.SchemaDefaultFunc {
		if envDefaults {
			return f
		}
		return nil
	}
	describe := func(provider, daemon string) string {
		if envDefaults {
			return provider
		}
		return daemon
	}

	return &schema.Schema{
		Type:     schema.TypeSet,
		Optional: true,
		Elem: &schema.Resource{
			Schema: map[string]*schema.Schema{
				"address": {
					Type:         schema.TypeString,
					Required:     true,
					ValidateFunc: validation.StringIsNotEmpty,
					Description:  "Address of the registry",
				},

				"username": {
					Type:        schema.TypeString,
					Optional:    true,
					DefaultFunc: envDefault(schema.EnvDefaultFunc("DOCKER_REGISTRY_USER", "")),
					Description: describe("Username for the registry. Defaults to `DOCKER_REGISTRY_USER` env variable if set.", "Username for the registry."),
				},

				"password": {
					Type:        schema.TypeString,
					Optional:    true,
					Sensitive:   true,
					DefaultFunc: envDefault(schema.EnvDefaultFunc("DOCKER_REGISTRY_PASS", "")),
					Description: describe("Password for the registry. Defaults to `DOCKER_REGISTRY_PASS` env variable if set.", "Password for the registry. Stored in state."),
				},

				"config_file": {
					Type:     schema.TypeString,
					Optional: true,
					DefaultFunc: envDefault(func() (interface{}, error) {
						return defaultRegistryAuthConfigFile(), nil
					}),
					Description: describe("Path to docker json file for registry auth. Defaults to `~/.docker/config.json`. If `DOCKER_CONFIG` env variable is set, the value of `DOCKER_CONFIG` is used as the path. `DOCKER_CONFIG` can be set to a directory (as per Docker CLI) or a file path directly. `config_file` has precedence over all other options.", "Path to docker json file for registry auth. `config_file` has precedence over all other options."),
				},
				"config_file_content": {
					Type:        schema.TypeString,
					Optional:    true,
					Description: "Plain content of the docker json file for registry auth. `config_file_content` has precedence over username/password.",
				},
				"auth_disabled": {
					Type:        schema.TypeBool,
					Optional:    true,
					Default:     false,
					Description: "Setting this to `true` will tell the provider that this registry does not need authentication. Due to the docker internals, the provider will use dummy credentials (see https://github.com/kreuzwerker/terraform-provider-docker/issues/470 for more information). Defaults to `false`.",
				},
			},
		},
	}
}
