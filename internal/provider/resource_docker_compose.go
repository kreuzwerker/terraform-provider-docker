//go:build !no_compose

package provider

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"runtime/debug"
	"sort"
	"strings"
	"time"

	composecli "github.com/compose-spec/compose-go/v2/cli"
	composetypes "github.com/compose-spec/compose-go/v2/types"
	composeapi "github.com/docker/compose/v2/pkg/api"
	compose "github.com/docker/compose/v2/pkg/compose"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

var (
	_ resource.Resource               = &dockerComposeResource{}
	_ resource.ResourceWithConfigure  = &dockerComposeResource{}
	_ resource.ResourceWithModifyPlan = &dockerComposeResource{}
)

var readComposeBuildInfo = debug.ReadBuildInfo

const (
	// composeAllProfiles is the profile which enables the services of every profile of a Compose project.
	composeAllProfiles = "*"
	// composeHealthStarting and composeHealthUnhealthy are the states of a health check which has not passed.
	composeHealthStarting  = "starting"
	composeHealthUnhealthy = "unhealthy"
)

type dockerComposeResource struct {
	providerConfig *ProviderConfig
}

type dockerComposeResourceModel struct {
	ID               types.String `tfsdk:"id"`
	ConfigPaths      types.List   `tfsdk:"config_paths"`
	ProjectDirectory types.String `tfsdk:"project_directory"`
	ProjectName      types.String `tfsdk:"project_name"`
	Profiles         types.List   `tfsdk:"profiles"`
	EnvFiles         types.List   `tfsdk:"env_files"`
	RemoveOrphans    types.Bool   `tfsdk:"remove_orphans"`
	Wait             types.Bool   `tfsdk:"wait"`
	WaitTimeout      types.String `tfsdk:"wait_timeout"`
	ContentHash      types.String `tfsdk:"content_hash"`
}

func NewDockerComposeResource() resource.Resource {
	return &dockerComposeResource{}
}

func (r *dockerComposeResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_compose"
}

func (r *dockerComposeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a Docker Compose application using the Docker Compose Go packages. The resource loads one or more Compose files and applies them with the equivalent of `docker compose up`, then removes them with the equivalent of `docker compose down`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The Compose project name used as the Terraform resource ID.",
				Computed:            true,
			},
			"config_paths": schema.ListAttribute{
				MarkdownDescription: "One or more Compose file paths, equivalent to repeating the `-f` flag with `docker compose`.",
				Required:            true,
				ElementType:         types.StringType,
			},
			"project_directory": schema.StringAttribute{
				MarkdownDescription: "Optional project directory used as the Compose working directory. If omitted, Compose uses the directory of the first file in `config_paths`.",
				Optional:            true,
			},
			"project_name": schema.StringAttribute{
				MarkdownDescription: "Optional Compose project name. If omitted, Compose derives the project name the same way as the CLI. Changing the project name replaces the Compose application.",
				Optional:            true,
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					// The project name identifies the containers and networks of the application. It is kept
					// once it is known, and another name is another application: the one of the old name
					// has to be removed instead of being left behind.
					stringplanmodifier.UseStateForUnknown(),
					stringplanmodifier.RequiresReplace(),
				},
			},
			"profiles": schema.ListAttribute{
				MarkdownDescription: "Optional list of Compose profiles to enable.",
				Optional:            true,
				ElementType:         types.StringType,
			},
			"env_files": schema.ListAttribute{
				MarkdownDescription: "Optional list of env files to load before parsing the Compose configuration. If omitted, Compose uses the default `.env` behavior.",
				Optional:            true,
				ElementType:         types.StringType,
			},
			"remove_orphans": schema.BoolAttribute{
				MarkdownDescription: "If `true`, remove containers for services that are no longer present in the Compose configuration during apply and destroy.",
				Optional:            true,
			},
			"wait": schema.BoolAttribute{
				MarkdownDescription: "If `true`, wait until services reach the running or healthy state before returning from apply.",
				Optional:            true,
			},
			"wait_timeout": schema.StringAttribute{
				MarkdownDescription: "Optional duration for `wait`, for example `30s` or `2m`. The apply fails if a service is not healthy by then.",
				Optional:            true,
			},
			"content_hash": schema.StringAttribute{
				MarkdownDescription: "SHA-256 hex digest of the contents of listed `config_paths` then `env_files`, in attribute order. Computed at plan time so in-place edits to those files trigger an update. It is empty after a refresh which found a service without a container, so the next apply starts the service again.",
				Computed:            true,
			},
		},
	}
}

func (r *dockerComposeResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	providerConfig, ok := req.ProviderData.(*ProviderConfig)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *ProviderConfig, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}

	r.providerConfig = providerConfig
}

func (r *dockerComposeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan dockerComposeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	project, service := r.prepareComposeProject(ctx, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	upOptions, ok := buildComposeUpOptions(plan, project, &resp.Diagnostics)
	if !ok || resp.Diagnostics.HasError() {
		return
	}

	contentHash, hashDiags := computeComposeContentHash(ctx, plan)
	resp.Diagnostics.Append(hashDiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	plan.ProjectName = types.StringValue(project.Name)
	plan.ID = types.StringValue(project.Name)
	plan.ContentHash = types.StringValue(contentHash)

	// An application which fails to be created or started may have containers and networks by
	// then. It is stored in the state together with the error, so Terraform marks it as tainted
	// and removes it with the next apply or destroy instead of leaving it behind.
	if err := service.Create(ctx, project, upOptions.Create); err != nil {
		resp.Diagnostics.AddError("Docker Compose create failed", err.Error())
	} else if err := startComposeProject(ctx, service, project.Name, upOptions.Start); err != nil {
		resp.Diagnostics.AddError("Docker Compose start failed", err.Error())
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *dockerComposeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state dockerComposeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	projectName := strings.TrimSpace(state.ProjectName.ValueString())
	if projectName == "" {
		resp.State.RemoveResource(ctx)
		return
	}

	service := r.newComposeService(ctx, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	containers, err := service.Ps(ctx, projectName, composeapi.PsOptions{All: true})
	if err != nil {
		if composeapi.IsNotFoundError(err) {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError("Docker Compose read failed", err.Error())
		return
	}

	if len(containers) == 0 {
		resp.State.RemoveResource(ctx)
		return
	}

	// Seed content_hash after provider upgrade when the attribute was not present.
	// Do not refresh from disk when already set, so drift remains visible at plan time.
	if state.ContentHash.IsNull() {
		contentHash, hashDiags := computeComposeContentHash(ctx, state)
		resp.Diagnostics.Append(hashDiags...)
		if resp.Diagnostics.HasError() {
			return
		}
		state.ContentHash = types.StringValue(contentHash)
	}

	// A service whose containers were removed outside of Terraform has to come back. The content
	// hash is the attribute which is compared at plan time, so it is cleared: the next plan
	// shows an update, which starts the missing service again.
	if project, loadDiags := loadComposeProject(ctx, state); !loadDiags.HasError() {
		if missingServices := composeMissingServices(project, containers); len(missingServices) > 0 {
			tflog.Warn(ctx, "Services of the Compose project have no container", map[string]interface{}{
				"project":  projectName,
				"services": strings.Join(missingServices, ", "),
			})
			state.ContentHash = types.StringValue("")
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *dockerComposeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan dockerComposeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	project, service := r.prepareComposeProject(ctx, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	upOptions, ok := buildComposeUpOptions(plan, project, &resp.Diagnostics)
	if !ok || resp.Diagnostics.HasError() {
		return
	}

	if err := service.Create(ctx, project, upOptions.Create); err != nil {
		resp.Diagnostics.AddError("Docker Compose update create failed", err.Error())
		return
	}

	if err := startComposeProject(ctx, service, project.Name, upOptions.Start); err != nil {
		resp.Diagnostics.AddError("Docker Compose update start failed", err.Error())
		return
	}

	contentHash, hashDiags := computeComposeContentHash(ctx, plan)
	resp.Diagnostics.Append(hashDiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	plan.ProjectName = types.StringValue(project.Name)
	plan.ID = types.StringValue(project.Name)
	plan.ContentHash = types.StringValue(contentHash)

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *dockerComposeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state dockerComposeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	projectName := strings.TrimSpace(state.ProjectName.ValueString())
	if projectName == "" {
		return
	}

	service := r.newComposeService(ctx, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	var project *composetypes.Project
	loadedProject, diags := loadComposeProjectForRemoval(ctx, state)
	if diags.HasError() {
		// The Compose files may be gone or broken by now. That must not keep the application
		// alive: Compose then removes the containers and networks which carry the project name.
		diags = composeErrorsAsWarnings(diags, "The Compose application is removed by its project name instead.")
	} else {
		project = loadedProject
	}
	resp.Diagnostics.Append(diags...)

	if err := service.Down(ctx, projectName, composeapi.DownOptions{
		Project:       project,
		RemoveOrphans: state.RemoveOrphans.ValueBool(),
	}); err != nil && !composeapi.IsNotFoundError(err) {
		resp.Diagnostics.AddError("Docker Compose destroy failed", err.Error())
	}
}

func (r *dockerComposeResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan dockerComposeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if plan.ConfigPaths.IsUnknown() || plan.EnvFiles.IsUnknown() {
		plan.ContentHash = types.StringUnknown()
		resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
		return
	}

	contentHash, hashDiags := computeComposeContentHash(ctx, plan)
	resp.Diagnostics.Append(hashDiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	plan.ContentHash = types.StringValue(contentHash)
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
}

func (r *dockerComposeResource) prepareComposeProject(ctx context.Context, model dockerComposeResourceModel, diags *diag.Diagnostics) (*composetypes.Project, composeapi.Service) {
	project, loadDiags := loadComposeProject(ctx, model)
	diags.Append(loadDiags...)
	if diags.HasError() {
		return nil, nil
	}

	service := r.newComposeService(ctx, diags)
	if diags.HasError() {
		return nil, nil
	}

	return project, service
}

func (r *dockerComposeResource) newComposeService(ctx context.Context, diags *diag.Diagnostics) composeapi.Service {
	if r.providerConfig == nil {
		diags.AddError("Provider not configured", "The provider configuration is unavailable for docker_compose resource operations.")
		return nil
	}

	client, err := r.providerConfig.MakeClient(ctx, nil)
	if err != nil {
		diags.AddError("Docker client error", fmt.Sprintf("Unable to create Docker client: %s", err))
		return nil
	}

	dockerCli, err := createAndInitDockerCli(client)
	if err != nil {
		diags.AddError("Docker CLI error", err.Error())
		return nil
	}

	return compose.NewComposeService(dockerCli)
}

func buildComposeUpOptions(model dockerComposeResourceModel, project *composetypes.Project, diags *diag.Diagnostics) (composeapi.UpOptions, bool) {
	waitTimeout, ok := parseDurationAttribute("wait_timeout", model.WaitTimeout, diags)
	if !ok {
		return composeapi.UpOptions{}, false
	}

	return composeapi.UpOptions{
		Create: composeapi.CreateOptions{
			RemoveOrphans: model.RemoveOrphans.ValueBool(),
		},
		Start: composeapi.StartOptions{
			Project:     project,
			Wait:        model.Wait.ValueBool(),
			WaitTimeout: waitTimeout,
		},
	}, true
}

// startComposeProject starts the services of the project and waits for them if that is asked for.
// Compose stops waiting without an error when the wait timeout expires, so the services are
// looked at once more: the apply must not succeed while a service is not healthy.
func startComposeProject(ctx context.Context, service composeapi.Service, projectName string, options composeapi.StartOptions) error {
	if err := service.Start(ctx, projectName, options); err != nil {
		return err
	}

	if !options.Wait || options.WaitTimeout <= 0 {
		return nil
	}

	containers, err := service.Ps(ctx, projectName, composeapi.PsOptions{All: true})
	if err != nil {
		return err
	}

	if notHealthy := composeServicesNotHealthy(containers); len(notHealthy) > 0 {
		return fmt.Errorf("application not healthy after %s: %s", options.WaitTimeout, strings.Join(notHealthy, ", "))
	}

	return nil
}

// composeServicesNotHealthy returns the services with a container whose health check has not
// passed, together with the state of the health check, in alphabetical order.
func composeServicesNotHealthy(containers []composeapi.ContainerSummary) []string {
	notHealthy := []string{}
	for _, container := range containers {
		if container.Health == composeHealthStarting || container.Health == composeHealthUnhealthy {
			notHealthy = append(notHealthy, fmt.Sprintf("service %s is %s", container.Service, container.Health))
		}
	}
	sort.Strings(notHealthy)

	return notHealthy
}

func loadComposeProject(ctx context.Context, model dockerComposeResourceModel) (*composetypes.Project, diag.Diagnostics) {
	var diags diag.Diagnostics

	configPaths, attrDiags := listToStrings(ctx, model.ConfigPaths)
	diags.Append(attrDiags...)
	if diags.HasError() {
		return nil, diags
	}

	if len(configPaths) == 0 {
		diags.AddError("Invalid compose files", "Attribute `config_paths` must contain at least one Compose file path.")
		return nil, diags
	}

	profiles, attrDiags := listToStrings(ctx, model.Profiles)
	diags.Append(attrDiags...)
	if diags.HasError() {
		return nil, diags
	}

	envFiles, attrDiags := listToStrings(ctx, model.EnvFiles)
	diags.Append(attrDiags...)
	if diags.HasError() {
		return nil, diags
	}

	projectOptionsFns := []composecli.ProjectOptionsFn{
		composecli.WithWorkingDirectory(strings.TrimSpace(model.ProjectDirectory.ValueString())),
		composecli.WithOsEnv,
		composecli.WithEnvFiles(envFiles...),
		composecli.WithDotEnv,
		composecli.WithDefaultProfiles(profiles...),
		composecli.WithResolvedPaths(true),
	}

	if projectName := strings.TrimSpace(model.ProjectName.ValueString()); projectName != "" {
		projectOptionsFns = append(projectOptionsFns, composecli.WithName(projectName))
	}

	projectOptions, err := composecli.NewProjectOptions(configPaths, projectOptionsFns...)
	if err != nil {
		diags.AddError("Invalid Compose options", err.Error())
		return nil, diags
	}

	project, err := projectOptions.LoadProject(ctx)
	if err != nil {
		diags.AddError("Docker Compose project load failed", err.Error())
		return nil, diags
	}

	for serviceName, service := range project.Services {
		service.CustomLabels = map[string]string{
			composeapi.ProjectLabel:     project.Name,
			composeapi.ServiceLabel:     serviceName,
			composeapi.VersionLabel:     composeVersionLabel(),
			composeapi.WorkingDirLabel:  project.WorkingDir,
			composeapi.ConfigFilesLabel: strings.Join(project.ComposeFiles, ","),
			composeapi.OneoffLabel:      "False",
		}
		if len(envFiles) != 0 {
			service.CustomLabels[composeapi.EnvironmentFileLabel] = strings.Join(envFiles, ",")
		}
		project.Services[serviceName] = service
	}

	return project, diags
}

// composeMissingServices returns the services of the project which should have a container but
// have none, in alphabetical order. A container which exists but does not run is not missing: a
// service is allowed to end.
func composeMissingServices(project *composetypes.Project, containers []composeapi.ContainerSummary) []string {
	servicesWithContainer := make(map[string]bool, len(containers))
	for _, container := range containers {
		servicesWithContainer[container.Service] = true
	}

	missingServices := []string{}
	for serviceName, service := range project.Services {
		if service.GetScale() > 0 && !servicesWithContainer[serviceName] {
			missingServices = append(missingServices, serviceName)
		}
	}
	sort.Strings(missingServices)

	return missingServices
}

// loadComposeProjectForRemoval loads the Compose project with every profile enabled. The
// containers of a profile which an earlier apply had enabled belong to the application as well
// and must not be left behind when the application is removed.
func loadComposeProjectForRemoval(ctx context.Context, model dockerComposeResourceModel) (*composetypes.Project, diag.Diagnostics) {
	model.Profiles = types.ListValueMust(types.StringType, []attr.Value{types.StringValue(composeAllProfiles)})

	return loadComposeProject(ctx, model)
}

// composeErrorsAsWarnings turns the errors of the diagnostics into warnings and appends the hint
// to their details.
func composeErrorsAsWarnings(diags diag.Diagnostics, hint string) diag.Diagnostics {
	var warnings diag.Diagnostics
	for _, diagnostic := range diags {
		if diagnostic.Severity() != diag.SeverityError {
			warnings.Append(diagnostic)
			continue
		}

		warnings.AddWarning(diagnostic.Summary(), strings.TrimSpace(diagnostic.Detail()+"\n\n"+hint))
	}

	return warnings
}

func composeVersionLabel() string {
	return composeVersionLabelFor(composeapi.ComposeVersion, readComposeBuildInfo)
}

func composeVersionLabelFor(composeVersion string, readBuildInfo func() (*debug.BuildInfo, bool)) string {
	if version := normalizeComposeVersion(composeVersion); version != "" {
		return version
	}

	buildInfo, ok := readBuildInfo()
	if !ok {
		return "unknown"
	}

	for _, dep := range buildInfo.Deps {
		if dep.Path == "github.com/docker/compose/v2" {
			return normalizeComposeVersion(dep.Version)
		}
	}

	return "unknown"
}

func normalizeComposeVersion(version string) string {
	version = strings.TrimSpace(version)
	if strings.HasPrefix(version, "v") {
		return strings.TrimPrefix(version, "v")
	}
	return version
}

func listToStrings(ctx context.Context, value types.List) ([]string, diag.Diagnostics) {
	if value.IsNull() || value.IsUnknown() {
		return nil, nil
	}

	var values []string
	diags := value.ElementsAs(ctx, &values, false)
	return values, diags
}

func computeComposeContentHash(ctx context.Context, model dockerComposeResourceModel) (string, diag.Diagnostics) {
	var diags diag.Diagnostics

	configPaths, attrDiags := listToStrings(ctx, model.ConfigPaths)
	diags.Append(attrDiags...)
	if diags.HasError() {
		return "", diags
	}

	envFiles, attrDiags := listToStrings(ctx, model.EnvFiles)
	diags.Append(attrDiags...)
	if diags.HasError() {
		return "", diags
	}

	paths := make([]string, 0, len(configPaths)+len(envFiles))
	paths = append(paths, configPaths...)
	paths = append(paths, envFiles...)

	hash, err := hashComposeContentFiles(paths)
	if err != nil {
		diags.AddError("Compose content hash failed", err.Error())
		return "", diags
	}

	return hash, diags
}

// hashComposeContentFiles returns the SHA-256 hex digest of the listed files
// in order. Each file is length-prefixed (uint64 big-endian) before its bytes
// so adjacent file boundaries cannot collide. Missing or unreadable paths
// return an error.
func hashComposeContentFiles(paths []string) (string, error) {
	hasher := sha256.New()
	var lengthBuf [8]byte
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("unable to read listed compose content file %q: %w", path, err)
		}
		binary.BigEndian.PutUint64(lengthBuf[:], uint64(len(data)))
		if _, err := hasher.Write(lengthBuf[:]); err != nil {
			return "", err
		}
		if _, err := hasher.Write(data); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func parseDurationAttribute(name string, value types.String, diags *diag.Diagnostics) (time.Duration, bool) {
	if value.IsNull() || value.IsUnknown() {
		return 0, true
	}

	rawValue := strings.TrimSpace(value.ValueString())
	if rawValue == "" {
		return 0, true
	}

	duration, err := time.ParseDuration(rawValue)
	if err != nil {
		diags.AddError("Invalid duration", fmt.Sprintf("Attribute `%s` must be a valid duration such as `30s` or `2m`: %s", name, err))
		return 0, false
	}

	return duration, true
}
