package provider

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	composetypes "github.com/compose-spec/compose-go/v2/types"
	composeapi "github.com/docker/compose/v2/pkg/api"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestComposeVersionLabel_FallbackToBuildInfo(t *testing.T) {
	got := composeVersionLabelFor("", debug.ReadBuildInfo)
	if got == "" {
		t.Fatal("compose version label must not be empty")
	}

	expected := "unknown"
	if buildInfo, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range buildInfo.Deps {
			if dep.Path == "github.com/docker/compose/v2" {
				expected = strings.TrimPrefix(dep.Version, "v")
				break
			}
		}
	}

	if got != expected {
		t.Fatalf("compose version label = %q, want %q", got, expected)
	}
}

func TestHashComposeContentFiles_StableDigest(t *testing.T) {
	dir := t.TempDir()
	composePath := filepath.Join(dir, "compose.yaml")
	envPath := filepath.Join(dir, "app.env")

	if err := os.WriteFile(composePath, []byte("services:\n  web:\n    image: nginx\n"), 0o644); err != nil {
		t.Fatalf("write compose: %v", err)
	}
	if err := os.WriteFile(envPath, []byte("FOO=bar\n"), 0o644); err != nil {
		t.Fatalf("write env: %v", err)
	}

	paths := []string{composePath, envPath}
	first, err := hashComposeContentFiles(paths)
	if err != nil {
		t.Fatalf("hashComposeContentFiles() error = %v", err)
	}
	second, err := hashComposeContentFiles(paths)
	if err != nil {
		t.Fatalf("hashComposeContentFiles() second call error = %v", err)
	}
	if first != second {
		t.Fatalf("digest not stable: %q != %q", first, second)
	}

	sum := sha256.New()
	var lengthBuf [8]byte
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %q: %v", path, err)
		}
		binary.BigEndian.PutUint64(lengthBuf[:], uint64(len(data)))
		sum.Write(lengthBuf[:])
		sum.Write(data)
	}
	want := hex.EncodeToString(sum.Sum(nil))
	if first != want {
		t.Fatalf("digest = %q, want %q", first, want)
	}
}

func TestHashComposeContentFiles_OrderMatters(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.yaml")
	b := filepath.Join(dir, "b.yaml")
	if err := os.WriteFile(a, []byte("aaa"), 0o644); err != nil {
		t.Fatalf("write a: %v", err)
	}
	if err := os.WriteFile(b, []byte("bbb"), 0o644); err != nil {
		t.Fatalf("write b: %v", err)
	}

	ab, err := hashComposeContentFiles([]string{a, b})
	if err != nil {
		t.Fatalf("hash a,b: %v", err)
	}
	ba, err := hashComposeContentFiles([]string{b, a})
	if err != nil {
		t.Fatalf("hash b,a: %v", err)
	}
	if ab == ba {
		t.Fatalf("expected order-sensitive digests, both were %q", ab)
	}
}

func TestHashComposeContentFiles_MissingFile(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "compose.yaml")
	if err := os.WriteFile(existing, []byte("ok"), 0o644); err != nil {
		t.Fatalf("write existing: %v", err)
	}

	_, err := hashComposeContentFiles([]string{existing, filepath.Join(dir, "missing.env")})
	if err == nil {
		t.Fatal("expected error for missing listed file")
	}
	if !strings.Contains(err.Error(), "missing.env") {
		t.Fatalf("error = %v, want path mention", err)
	}
}

func TestDockerComposeSchema_ProjectNameReplaces(t *testing.T) {
	ctx := context.Background()
	var response resource.SchemaResponse
	NewDockerComposeResource().Schema(ctx, resource.SchemaRequest{}, &response)

	attribute, ok := response.Schema.Attributes["project_name"].(schema.StringAttribute)
	if !ok {
		t.Fatalf("project_name is not a string attribute: %T", response.Schema.Attributes["project_name"])
	}

	// the name is kept once it is known, another name must replace the application
	var descriptions []string
	for _, planModifier := range attribute.PlanModifiers {
		descriptions = append(descriptions, planModifier.Description(ctx))
	}
	if len(descriptions) != 2 ||
		!strings.Contains(descriptions[0], "state will not change") ||
		!strings.Contains(descriptions[1], "destroy and recreate") {
		t.Fatalf("project_name must use the state for an unknown value and require a replacement, got %q", descriptions)
	}
}

func TestComposeMissingServices(t *testing.T) {
	noReplicas := 0
	project := &composetypes.Project{
		Name: "app",
		Services: composetypes.Services{
			"web":    composetypes.ServiceConfig{Name: "web"},
			"worker": composetypes.ServiceConfig{Name: "worker"},
			"job":    composetypes.ServiceConfig{Name: "job"},
			"idle":   composetypes.ServiceConfig{Name: "idle", Scale: &noReplicas},
		},
	}

	cases := []struct {
		name       string
		containers []composeapi.ContainerSummary
		expected   string
	}{
		{
			name: "Should report nothing if every service has a container",
			containers: []composeapi.ContainerSummary{
				{Service: "web", State: "running"},
				{Service: "worker", State: "running"},
				{Service: "job", State: "running"},
			},
			expected: "",
		},
		{
			name: "Should not report a service whose container has ended",
			containers: []composeapi.ContainerSummary{
				{Service: "web", State: "running"},
				{Service: "worker", State: "running"},
				{Service: "job", State: "exited"},
			},
			expected: "",
		},
		{
			name: "Should report the services without a container in alphabetical order",
			containers: []composeapi.ContainerSummary{
				{Service: "web", State: "running"},
				{Service: "web", State: "running"},
				{Service: "orphan", State: "running"},
			},
			expected: "job,worker",
		},
		{
			name:       "Should report every service but the ones without replicas if there is no container",
			containers: nil,
			expected:   "job,web,worker",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := strings.Join(composeMissingServices(project, c.containers), ","); got != c.expected {
				t.Fatalf("missing services = %q, want %q", got, c.expected)
			}
		})
	}
}

func TestLoadComposeProjectForRemoval_EnablesEveryProfile(t *testing.T) {
	ctx := context.Background()
	composePath := filepath.Join(t.TempDir(), "compose.yaml")
	composeFile := "services:\n" +
		"  app:\n    image: busybox:1.35.0\n" +
		"  optional:\n    image: busybox:1.35.0\n    profiles:\n      - extras\n"
	if err := os.WriteFile(composePath, []byte(composeFile), 0o644); err != nil {
		t.Fatalf("write compose: %v", err)
	}

	// the profile is no longer enabled in the state of the resource
	model := dockerComposeResourceModel{
		ConfigPaths: types.ListValueMust(types.StringType, []attr.Value{types.StringValue(composePath)}),
		ProjectName: types.StringValue("app"),
		Profiles:    types.ListNull(types.StringType),
		EnvFiles:    types.ListNull(types.StringType),
	}

	project, diags := loadComposeProject(ctx, model)
	if diags.HasError() {
		t.Fatalf("loadComposeProject() diagnostics = %v", diags)
	}
	if got := strings.Join(project.ServiceNames(), ","); got != "app" {
		t.Fatalf("services of the applied project = %q, want %q", got, "app")
	}

	project, diags = loadComposeProjectForRemoval(ctx, model)
	if diags.HasError() {
		t.Fatalf("loadComposeProjectForRemoval() diagnostics = %v", diags)
	}
	if got := strings.Join(project.ServiceNames(), ","); got != "app,optional" {
		t.Fatalf("services of the project to remove = %q, want %q", got, "app,optional")
	}
}

func TestComposeServicesNotHealthy(t *testing.T) {
	cases := []struct {
		name       string
		containers []composeapi.ContainerSummary
		expected   string
	}{
		{
			name: "Should accept services which are healthy, have no health check or have ended",
			containers: []composeapi.ContainerSummary{
				{Service: "web", State: "running", Health: "healthy"},
				{Service: "worker", State: "running"},
				{Service: "job", State: "exited"},
			},
			expected: "",
		},
		{
			name: "Should report the services whose health check has not passed in alphabetical order",
			containers: []composeapi.ContainerSummary{
				{Service: "web", State: "running", Health: "starting"},
				{Service: "worker", State: "running", Health: "healthy"},
				{Service: "db", State: "running", Health: "unhealthy"},
			},
			expected: "service db is unhealthy, service web is starting",
		},
		{
			name:       "Should accept a project without containers",
			containers: nil,
			expected:   "",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := strings.Join(composeServicesNotHealthy(c.containers), ", "); got != c.expected {
				t.Fatalf("services which are not healthy = %q, want %q", got, c.expected)
			}
		})
	}
}

func TestComposeErrorsAsWarnings(t *testing.T) {
	var diags diag.Diagnostics
	diags.AddWarning("Deprecated", "the attribute is deprecated")
	diags.AddError("Docker Compose project load failed", "open compose.yaml: no such file or directory")

	warnings := composeErrorsAsWarnings(diags, "The Compose application is removed by its project name instead.")
	if warnings.HasError() {
		t.Fatalf("expected no error, got %v", warnings.Errors())
	}
	if len(warnings) != 2 {
		t.Fatalf("expected 2 warnings, got %d: %v", len(warnings), warnings)
	}
	if warnings[0].Summary() != "Deprecated" || warnings[0].Detail() != "the attribute is deprecated" {
		t.Fatalf("a warning must be kept as it is, got %q: %q", warnings[0].Summary(), warnings[0].Detail())
	}
	if warnings[1].Summary() != "Docker Compose project load failed" {
		t.Fatalf("summary = %q, want the summary of the error", warnings[1].Summary())
	}
	expectedDetail := "open compose.yaml: no such file or directory\n\nThe Compose application is removed by its project name instead."
	if warnings[1].Detail() != expectedDetail {
		t.Fatalf("detail = %q, want %q", warnings[1].Detail(), expectedDetail)
	}
}
