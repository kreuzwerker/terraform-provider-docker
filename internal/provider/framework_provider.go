package provider

import (
	"context"
	"os"
	"os/user"
	"strings"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	sdkschema "github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// Ensure the implementation satisfies the expected interfaces.
var (
	_ provider.Provider            = &frameworkProvider{}
	_ provider.ProviderWithActions = &frameworkProvider{}
)

type frameworkProviderModel struct {
	Host                     types.String `tfsdk:"host"`
	Context                  types.String `tfsdk:"context"`
	SSHOpts                  types.List   `tfsdk:"ssh_opts"`
	CaMaterial               types.String `tfsdk:"ca_material"`
	CertMaterial             types.String `tfsdk:"cert_material"`
	KeyMaterial              types.String `tfsdk:"key_material"`
	CertPath                 types.String `tfsdk:"cert_path"`
	DisableDockerDaemonCheck types.Bool   `tfsdk:"disable_docker_daemon_check"`
	RegistryAuth             types.Set    `tfsdk:"registry_auth"`
}

type frameworkRegistryAuthModel struct {
	Address           types.String `tfsdk:"address"`
	Username          types.String `tfsdk:"username"`
	Password          types.String `tfsdk:"password"`
	ConfigFile        types.String `tfsdk:"config_file"`
	ConfigFileContent types.String `tfsdk:"config_file_content"`
	AuthDisabled      types.Bool   `tfsdk:"auth_disabled"`
}

// frameworkRegistryAuthList converts the registry_auth blocks into the form of the SDK v2
// provider and applies the defaults of its schema, so both providers resolve the
// credentials with registryAuthListToAuthConfigs.
func frameworkRegistryAuthList(registryAuths []frameworkRegistryAuthModel) []interface{} {
	authList := make([]interface{}, 0, len(registryAuths))
	for _, registryAuth := range registryAuths {
		username := registryAuth.Username.ValueString()
		if registryAuth.Username.IsNull() {
			username = os.Getenv("DOCKER_REGISTRY_USER")
		}

		password := registryAuth.Password.ValueString()
		if registryAuth.Password.IsNull() {
			password = os.Getenv("DOCKER_REGISTRY_PASS")
		}

		configFile := registryAuth.ConfigFile.ValueString()
		if registryAuth.ConfigFile.IsNull() {
			configFile = defaultRegistryAuthConfigFile()
		}

		authList = append(authList, map[string]interface{}{
			"address":             registryAuth.Address.ValueString(),
			"username":            username,
			"password":            password,
			"config_file":         configFile,
			"config_file_content": registryAuth.ConfigFileContent.ValueString(),
			"auth_disabled":       registryAuth.AuthDisabled.ValueBool(),
		})
	}

	return authList
}

// frameworkProvider is the provider implementation using the Plugin Framework.
// This provider will be muxed with the SDK v2 provider to allow gradual migration.
type frameworkProvider struct {
	// version is set to the provider version on release, "dev" when the
	// provider is built and ran locally, and "test" when running acceptance
	// testing.
	version string
}

// NewFrameworkProvider returns a new instance of the Plugin Framework provider.
func NewFrameworkProvider(version string) func() provider.Provider {
	return func() provider.Provider {
		return &frameworkProvider{
			version: version,
		}
	}
}

// Metadata returns the provider type name.
func (p *frameworkProvider) Metadata(ctx context.Context, req provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "docker"
	resp.Version = p.version
}

// Schema defines the provider-level schema for configuration data.
// This schema must match the SDK v2 provider schema exactly for muxing to work.
func (p *frameworkProvider) Schema(ctx context.Context, req provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"host": schema.StringAttribute{
				MarkdownDescription: "The address of the Docker daemon or the Podman API service. Can also be set via `DOCKER_HOST` environment variable. Defaults to `unix:///var/run/docker.sock`, or `npipe:////./pipe/docker_engine` on Windows. If the socket of Docker is not found, the socket of Podman is used.",
				Optional:            true,
			},
			"context": schema.StringAttribute{
				MarkdownDescription: "The name of the Docker context to use. Can also be set via `DOCKER_CONTEXT` environment variable. Overrides the `host` if set.",
				Optional:            true,
			},
			"ssh_opts": schema.ListAttribute{
				MarkdownDescription: "Additional SSH option flags to be appended when using `ssh://` protocol",
				Optional:            true,
				ElementType:         types.StringType,
			},
			"ca_material": schema.StringAttribute{
				MarkdownDescription: "PEM-encoded content of Docker host CA certificate",
				Optional:            true,
			},
			"cert_material": schema.StringAttribute{
				MarkdownDescription: "PEM-encoded content of Docker client certificate",
				Optional:            true,
			},
			"key_material": schema.StringAttribute{
				MarkdownDescription: "PEM-encoded content of Docker client private key",
				Optional:            true,
			},
			"cert_path": schema.StringAttribute{
				MarkdownDescription: "Path to directory with Docker TLS config",
				Optional:            true,
			},
			"disable_docker_daemon_check": schema.BoolAttribute{
				MarkdownDescription: "If set to `true`, the provider will not check if the Docker daemon is running. This is useful for resources/data_sourcess that do not require a running Docker daemon, such as the data source `docker_registry_image`.",
				Optional:            true,
			},
		},
		Blocks: map[string]schema.Block{
			"registry_auth": schema.SetNestedBlock{
				NestedObject: schema.NestedBlockObject{
					Attributes: map[string]schema.Attribute{
						"address": schema.StringAttribute{
							MarkdownDescription: "Address of the registry",
							Required:            true,
						},
						"username": schema.StringAttribute{
							MarkdownDescription: "Username for the registry. Defaults to `DOCKER_REGISTRY_USER` env variable if set.",
							Optional:            true,
						},
						"password": schema.StringAttribute{
							MarkdownDescription: "Password for the registry. Defaults to `DOCKER_REGISTRY_PASS` env variable if set.",
							Optional:            true,
							Sensitive:           true,
						},
						"config_file": schema.StringAttribute{
							MarkdownDescription: "Path to docker json file for registry auth. Defaults to `~/.docker/config.json`. If `DOCKER_CONFIG` env variable is set, the value of `DOCKER_CONFIG` is used as the path. `DOCKER_CONFIG` can be set to a directory (as per Docker CLI) or a file path directly. `config_file` has precedence over all other options.",
							Optional:            true,
						},
						"config_file_content": schema.StringAttribute{
							MarkdownDescription: "Plain content of the docker json file for registry auth. `config_file_content` has precedence over username/password.",
							Optional:            true,
						},
						"auth_disabled": schema.BoolAttribute{
							MarkdownDescription: "Setting this to `true` will tell the provider that this registry does not need authentication. Due to the docker internals, the provider will use dummy credentials (see https://github.com/kreuzwerker/terraform-provider-docker/issues/470 for more information). Defaults to `false`.",
							Optional:            true,
						},
					},
				},
			},
		},
	}
}

// Configure prepares a Docker API client for data sources and resources.
// For now, configuration is handled by the SDK v2 provider through muxing.
func (p *frameworkProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var config frameworkProviderModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	host := config.Host.ValueString()
	contextName := config.Context.ValueString()

	if config.Context.IsNull() || config.Context.IsUnknown() || contextName == "" {
		contextName = os.Getenv("DOCKER_CONTEXT")
	}

	if contextName != "" {
		currentUser, err := user.Current()
		if err != nil {
			resp.Diagnostics.AddError("Docker context error", "Could not determine current user for Docker context resolution: "+err.Error())
			return
		}

		contextHost, err := getContextHost(contextName, currentUser.HomeDir)
		if err != nil {
			resp.Diagnostics.AddError("Docker context error", "Error loading Docker context: "+err.Error())
			return
		}

		host = contextHost
	}

	if host == "" {
		host = defaultHost()
	}

	sshOpts := make([]string, 0)
	if !config.SSHOpts.IsNull() && !config.SSHOpts.IsUnknown() {
		resp.Diagnostics.Append(config.SSHOpts.ElementsAs(ctx, &sshOpts, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
	} else if value := os.Getenv("DOCKER_SSH_OPTS"); value != "" {
		sshOpts = strings.Fields(value)
	}

	caMaterial := config.CaMaterial.ValueString()
	if caMaterial == "" {
		caMaterial = os.Getenv("DOCKER_CA_MATERIAL")
	}

	certMaterial := config.CertMaterial.ValueString()
	if certMaterial == "" {
		certMaterial = os.Getenv("DOCKER_CERT_MATERIAL")
	}

	keyMaterial := config.KeyMaterial.ValueString()
	if keyMaterial == "" {
		keyMaterial = os.Getenv("DOCKER_KEY_MATERIAL")
	}

	certPath := config.CertPath.ValueString()
	if certPath == "" {
		certPath = os.Getenv("DOCKER_CERT_PATH")
	}

	authConfigs := &AuthConfigs{}
	if !config.RegistryAuth.IsNull() && !config.RegistryAuth.IsUnknown() {
		var registryAuths []frameworkRegistryAuthModel
		resp.Diagnostics.Append(config.RegistryAuth.ElementsAs(ctx, &registryAuths, false)...)
		if resp.Diagnostics.HasError() {
			return
		}

		if len(registryAuths) > 0 {
			var err error
			authConfigs, err = registryAuthListToAuthConfigs(frameworkRegistryAuthList(registryAuths))
			if err != nil {
				resp.Diagnostics.AddError("Registry auth error", "Error loading registry auth config: "+err.Error())
				return
			}
		}
	}

	providerConfig := &ProviderConfig{
		DefaultConfig: &Config{
			Host:                     host,
			SSHOpts:                  sshOpts,
			Ca:                       caMaterial,
			Cert:                     certMaterial,
			Key:                      keyMaterial,
			CertPath:                 certPath,
			DisableDockerDaemonCheck: config.DisableDockerDaemonCheck.ValueBool(),
		},
		Hosts:       map[string]*sdkschema.ResourceData{},
		AuthConfigs: authConfigs,
		clientCache: sync.Map{},
	}

	resp.ActionData = providerConfig
	resp.DataSourceData = providerConfig
	resp.ResourceData = providerConfig
}

// Resources returns the provider's resource implementations.
// Initially empty - resources will be migrated from SDK v2 gradually.
func (p *frameworkProvider) Resources(ctx context.Context) []func() resource.Resource {
	return composeResources()
}

// DataSources returns the provider's data source implementations.
// Initially empty - data sources will be migrated from SDK v2 gradually.
func (p *frameworkProvider) DataSources(ctx context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewDockerContainersDataSource,
		NewDockerRegistryImageTagsDataSource,
	}
}

func (p *frameworkProvider) Actions(ctx context.Context) []func() action.Action {
	return []func() action.Action{
		func() action.Action {
			return &DockerImageImportAction{}
		},
		func() action.Action {
			return &DockerImageSaveAction{}
		},
		func() action.Action {
			return &DockerImageLoadAction{}
		},
		func() action.Action {
			return &DockerContainerExportAction{}
		},
		func() action.Action {
			return &DockerExecAction{}
		},
		func() action.Action {
			return &DockerSystemPruneAction{}
		},
	}
}
