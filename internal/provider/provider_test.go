package provider

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/terraform-providers/terraform-provider-docker/internal/acctest"
)

var (
	// testAccProvider is the "main" provider instance
	//
	// This Provider can be used in testing code for API calls without requiring
	// the use of saving and referencing specific ProviderFactories instances.
	//
	// testAccPreCheck(t) must be called before using this provider instance.
	testAccProvider *schema.Provider
	// providerFactories are used to instantiate a provider during acceptance testing.
	// The factory function will be invoked for every Terraform CLI command executed
	// to create a provider server to which the CLI can reattach.
	providerFactories map[string]func() (*schema.Provider, error)
)

func init() {
	testAccProvider = New("dev")()
	providerFactories = map[string]func() (*schema.Provider, error){
		"docker": func() (*schema.Provider, error) {
			return New("dev")(), nil
		},
	}
}

func TestProvider_impl(t *testing.T) {
	var _ = New("dev")()
}

func TestProvider(t *testing.T) {
	if err := New("dev")().InternalValidate(); err != nil {
		t.Fatalf("err: %s", err)
	}
}

func TestProviderSetToRegistryAuth_StripsRepositoryPathFromServerAddress(t *testing.T) {
	authList := schema.NewSet(schema.HashResource(&schema.Resource{
		Schema: map[string]*schema.Schema{
			"address":             {Type: schema.TypeString},
			"username":            {Type: schema.TypeString},
			"password":            {Type: schema.TypeString},
			"config_file":         {Type: schema.TypeString},
			"config_file_content": {Type: schema.TypeString},
			"auth_disabled":       {Type: schema.TypeBool},
		},
	}), []interface{}{
		map[string]interface{}{
			"address":             "https://123456789012.dkr.ecr.eu-west-1.amazonaws.com/my-repo",
			"username":            "AWS",
			"password":            "AWS:test-password",
			"config_file":         "",
			"config_file_content": "",
			"auth_disabled":       false,
		},
	})

	authConfigs, err := providerSetToRegistryAuth(authList)
	if err != nil {
		t.Fatalf("unexpected providerSetToRegistryAuth error: %s", err)
	}

	authConfig, ok := authConfigs.Configs["123456789012.dkr.ecr.eu-west-1.amazonaws.com"]
	if !ok {
		t.Fatalf("expected auth config to be keyed by registry hostname, got %#v", authConfigs.Configs)
	}

	if authConfig.ServerAddress != "https://123456789012.dkr.ecr.eu-west-1.amazonaws.com" {
		t.Fatalf("want canonicalized server address, got %s", authConfig.ServerAddress)
	}

	if authConfig.Username != "AWS" {
		t.Fatalf("want username AWS, got %s", authConfig.Username)
	}
}

func TestFrameworkRegistryAuthList(t *testing.T) {
	t.Setenv("DOCKER_REGISTRY_USER", "env-user")
	t.Setenv("DOCKER_REGISTRY_PASS", "env-password")
	t.Setenv("DOCKER_CONFIG", "")

	authList := frameworkRegistryAuthList([]frameworkRegistryAuthModel{
		{
			Address:  types.StringValue("registry.example.com:5000"),
			Username: types.StringValue("user"),
			Password: types.StringValue("password"),
		},
		{
			Address: types.StringValue("https://env.example.com"),
		},
		{
			Address:           types.StringValue("content.example.com"),
			Username:          types.StringValue(""),
			ConfigFileContent: types.StringValue(`{"auths":{"content.example.com":{"auth":"Y29udGVudC11c2VyOmNvbnRlbnQtcGFzc3dvcmQ="}}}`),
		},
		{
			Address:      types.StringValue("open.example.com"),
			Username:     types.StringValue(""),
			AuthDisabled: types.BoolValue(true),
		},
	})

	if configFile := authList[0].(map[string]interface{})["config_file"]; configFile != "~/.docker/config.json" {
		t.Fatalf("want the default config file, got %s", configFile)
	}

	authConfigs, err := registryAuthListToAuthConfigs(authList)
	if err != nil {
		t.Fatalf("unexpected registryAuthListToAuthConfigs error: %s", err)
	}

	for registryHostname, expected := range map[string][2]string{
		"registry.example.com:5000": {"user", "password"},
		"env.example.com":           {"env-user", "env-password"},
		"content.example.com":       {"content-user", "content-password"},
		"open.example.com":          {"username", "password"},
	} {
		authConfig, ok := authConfigs.Configs[registryHostname]
		if !ok {
			t.Fatalf("expected an auth config for %s, got %#v", registryHostname, authConfigs.Configs)
		}
		if authConfig.Username != expected[0] || authConfig.Password != expected[1] {
			t.Fatalf("want credentials %v for %s, got %s / %s", expected, registryHostname, authConfig.Username, authConfig.Password)
		}
	}
}

func TestAccDockerProvider_WithIncompleteRegistryAuth(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config:      testAccDockerProviderWithIncompleteAuthConfig,
				ExpectError: regexp.MustCompile(`expected "registry_auth.0.address" to not be an empty string, got `),
			},
		},
	})
}

func TestAccDockerProvider_WithMultipleRegistryAuth(t *testing.T) {
	pushOptions := createPushImageOptions("127.0.0.1:15000/tftest-dockerregistryimage-testtest:1.0")
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "provider", "testAccDockerProviderMultipleRegistryAuth"), pushOptions.Registry),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("data.docker_registry_image.foobar", "sha256_digest"),
				),
			},
		},
	})
}

func TestAccDockerProvider_WithDisabledRegistryAuth(t *testing.T) {
	pushOptions := createPushImageOptions("http://127.0.0.1:15002/tftest-dockerregistryimage-testtest:1.0")
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "provider", "testAccDockerProviderDisabledRegistryAuth"), pushOptions.NormalizedRegistry),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("data.docker_registry_image.foobar", "sha256_digest"),
				),
			},
		},
	})
}

const (
	// podmanNoSwarmReason is the reason to skip tests of Docker Swarm features on Podman.
	podmanNoSwarmReason = "Podman does not support Docker Swarm (services, configs, nodes, overlay and ingress networks)"
	// podmanNoPluginsReason is the reason to skip tests of Docker plugins on Podman.
	podmanNoPluginsReason = "Podman does not support Docker plugins"
	// podmanNoClusterVolumesReason is the reason to skip tests of cluster volumes on Podman.
	podmanNoClusterVolumesReason = "Podman does not support cluster (CSI) volumes, they require Docker Swarm"
)

func testAccPreCheck(t *testing.T) {
	err := testAccProvider.Configure(context.Background(), terraform.NewResourceConfigRaw(nil))
	if err != nil {
		t.Fatal(err)
	}

	cmd := testAccContainerCLI(t, "version")
	if err := cmd.Run(); err != nil {
		t.Fatalf("Docker must be available: %s", err)
	}

	// Podman has no swarm mode. The tests which need it are skipped with skipIfPodman.
	if testAccIsPodman(t) {
		return
	}

	cmd = testAccContainerCLI(t, "node", "ls")
	if err := cmd.Run(); err != nil {
		cmd = testAccContainerCLI(t, "swarm", "init", "--advertise-addr", "127.0.0.1")
		if err := cmd.Run(); err != nil {
			t.Fatalf("Docker swarm could not be initialized: %s", err)
		}
	}
}

// testAccProviderConfig returns the configuration of the "main" provider instance.
// The provider is configured from the environment if testAccPreCheck was not called yet,
// so the helpers which rely on it can be used before resource.Test as well.
func testAccProviderConfig(t *testing.T) *ProviderConfig {
	t.Helper()

	if testAccProvider.Meta() == nil {
		err := testAccProvider.Configure(context.Background(), terraform.NewResourceConfigRaw(nil))
		if err != nil {
			t.Fatal(err)
		}
	}

	return testAccProvider.Meta().(*ProviderConfig)
}

// testAccIsPodman returns true if the acceptance tests run against Podman
// instead of Docker. The engine is detected with the client of the provider.
func testAccIsPodman(t *testing.T) bool {
	t.Helper()

	engine, err := testAccProviderConfig(t).Engine(context.Background())
	if err != nil {
		t.Fatalf("failed to detect the container engine: %s", err)
	}

	return engine.IsPodman
}

// testAccRunsOnPodman returns true if the acceptance tests are enabled and run against Podman.
// Unlike testAccIsPodman it needs no engine if the acceptance tests are disabled, so it can
// be used to build the configuration of a test before resource.Test skips the test.
func testAccRunsOnPodman(t *testing.T) bool {
	t.Helper()

	if os.Getenv(resource.EnvTfAcc) == "" {
		return false
	}

	return testAccIsPodman(t)
}

// testAccRunsOnRootlessPodman returns true if the acceptance tests are enabled and run against
// rootless Podman, which cannot do everything rootful Podman can, e.g. pin a container to CPUs.
func testAccRunsOnRootlessPodman(t *testing.T) bool {
	t.Helper()

	if !testAccRunsOnPodman(t) {
		return false
	}

	ctx := context.Background()
	client, err := testAccProviderConfig(t).MakeClient(ctx, nil)
	if err != nil {
		t.Fatalf("failed to create Docker client: %v", err)
	}
	info, err := client.Info(ctx)
	if err != nil {
		t.Fatalf("failed to get the info of the container engine: %s", err)
	}

	for _, securityOption := range info.SecurityOptions {
		if securityOption == "name=rootless" {
			return true
		}
	}

	return false
}

// skipIfPodman skips the test if it runs against Podman, e.g. because it covers a
// feature Podman does not support. Tests which are guarded by 'TF_ACC' must call it
// in their 'PreCheck' after testAccPreCheck, so no engine is needed to skip them.
func skipIfPodman(t *testing.T, reason string) {
	t.Helper()

	if testAccIsPodman(t) {
		t.Skipf("Skipping test on Podman: %s", reason)
	}
}

// skipIfNotPodman skips the test unless it runs against Podman.
func skipIfNotPodman(t *testing.T) {
	t.Helper()

	if !testAccIsPodman(t) {
		t.Skip("Skipping test: it only applies to Podman")
	}
}

// testAccContainerCLI returns the command which runs the container CLI with the given
// arguments against the engine of the tests. The CLI is 'docker' for Docker and 'podman'
// for Podman (if it is installed) and can be overridden with 'TEST_CONTAINER_CLI'.
func testAccContainerCLI(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()

	isPodman := testAccIsPodman(t)

	return acctest.Command(acctest.ContainerCLI(isPodman), isPodman, testAccProviderConfig(t).DefaultConfig.Host, args...)
}

// testAccDockerCLI returns the command which runs the Docker CLI with the given arguments
// against the engine of the tests. Use it only for commands the Podman CLI does not have,
// like 'docker buildx', and testAccContainerCLI for everything else.
func testAccDockerCLI(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()

	return acctest.Command(acctest.DockerCLI, testAccIsPodman(t), testAccProviderConfig(t).DefaultConfig.Host, args...)
}

// testAccCheckNvidiaGPURequired skips test if NVIDIA GPU is not available for CDI testing
func testAccCheckNvidiaGPURequired(t *testing.T) {
	// Check if nvidia-smi is available and can detect GPUs
	cmd := exec.Command("nvidia-smi", "-L")
	if err := cmd.Run(); err != nil {
		t.Skip("Skipping CDI test: no NVIDIA GPU detected")
	}
}

func TestGetContextHost_ValidContext(t *testing.T) {
	// Create a temporary directory to simulate Docker contexts
	tempDir := t.TempDir()
	contextName := "test-context"
	contextUUID := "1234-5678-91011"
	contextFilePath := fmt.Sprintf("%s/.docker/contexts/meta/%s/meta.json", tempDir, contextUUID)

	// Simulate a valid Docker context file
	contextData := `{
		"Name": "test-context",
		"Endpoints": {
			"docker": {
				"Host": "tcp://docker:2375"
			}
		}
	}`
	if err := os.MkdirAll(fmt.Sprintf("%s/.docker/contexts/meta/%s", tempDir, contextUUID), 0755); err != nil {
		t.Fatalf("Failed to create context directory: %s", err)
	}
	if err := os.WriteFile(contextFilePath, []byte(contextData), 0644); err != nil {
		t.Fatalf("Failed to write context file: %s", err)
	}

	// Test the function
	host, err := getContextHost(contextName, tempDir)
	if err != nil {
		t.Fatalf("Expected no error, got: %s", err)
	}
	if host != "tcp://docker:2375" {
		t.Fatalf("Expected host 'tcp://docker:2375', got: %s", host)
	}
}

func TestGetContextHost_InvalidContext(t *testing.T) {
	// Create a temporary directory to simulate Docker contexts
	tempDir := t.TempDir()

	if err := os.MkdirAll(fmt.Sprintf("%s/.docker/contexts/meta/foobar", tempDir), 0755); err != nil {
		t.Fatalf("Failed to create context directory: %s", err)
	}

	// Test the function with a non-existent context
	_, err := getContextHost("non-existent-context", tempDir)
	if err == nil || err.Error() != "context 'non-existent-context' not found" {
		t.Fatalf("Expected error 'context 'non-existent-context' not found', got: %v", err)
	}
}

const testAccDockerProviderWithIncompleteAuthConfig = `
provider "docker" {
	alias = "private"
	registry_auth {
	  address  = ""
	  username = ""
	  password = ""
	}
}
data "docker_registry_image" "foobar" {
	provider             = "docker.private"
	name                 = "localhost:15000/helloworld:1.0"
	insecure_skip_verify = true
}
`
