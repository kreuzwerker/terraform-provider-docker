package actiontests

import (
	"context"
	"fmt"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-mux/tf5to6server"
	"github.com/hashicorp/terraform-plugin-mux/tf6muxserver"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
	"github.com/terraform-providers/terraform-provider-docker/internal/acctest"
	providerpkg "github.com/terraform-providers/terraform-provider-docker/internal/provider"
)

func TestDockerExecAction_createsFileInBusyboxContainer(t *testing.T) {
	preCheckDocker(t)

	containerName := fmt.Sprintf("tf-acc-docker-exec-%d", time.Now().UnixNano())
	filePath := "/tmp/docker_exec_action_file"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.SkipBelow(tfversion.Version1_14_0),
		},
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "docker_image" "busybox" {
  name = "busybox:1.35.0"
}

resource "docker_container" "target" {
  name     = %q
  image    = docker_image.busybox.image_id
  must_run = true
  command  = ["sh", "-c", "sleep 300"]

  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.docker_exec.create_file]
    }
  }
}

action "docker_exec" "create_file" {
  config {
    container = docker_container.target.name
    command   = ["sh", "-c", "touch %s"]
  }
}
`, containerName, filePath),
				PostApplyFunc: func() {
					cmd := containerCLI("exec", containerName, "sh", "-c", "test -f "+filePath)
					if err := cmd.Run(); err != nil {
						t.Fatalf("expected file %q to exist in container %q: %s", filePath, containerName, err)
					}
				},
			},
		},
	})
}

func protoV6ProviderFactories() map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"docker": func() (tfprotov6.ProviderServer, error) {
			ctx := context.Background()

			upgradedSDKProvider, err := tf5to6server.UpgradeServer(ctx, providerpkg.New("test")().GRPCProvider)
			if err != nil {
				return nil, err
			}

			frameworkProviderServerFactory := providerserver.NewProtocol6WithError(providerpkg.NewFrameworkProvider("test")())

			muxServer, err := tf6muxserver.NewMuxServer(
				ctx,
				func() tfprotov6.ProviderServer {
					return upgradedSDKProvider
				},
				func() tfprotov6.ProviderServer {
					frameworkProviderServer, frameworkErr := frameworkProviderServerFactory()
					if frameworkErr != nil {
						panic(frameworkErr)
					}

					return frameworkProviderServer
				},
			)
			if err != nil {
				return nil, err
			}

			return muxServer.ProviderServer(), nil
		},
	}
}

func preCheckDocker(t *testing.T) {
	t.Helper()
	cmd := containerCLI("version")
	if err := cmd.Run(); err != nil {
		t.Fatalf("Docker must be available: %s", err)
	}
}

var (
	// testEngineOnce guards the detection of the engine the tests run against.
	testEngineOnce sync.Once
	// testEngineIsPodman is true if the tests run against Podman instead of Docker.
	testEngineIsPodman bool
	// testEngineHost is the address of the engine as it is used by the provider.
	testEngineHost string
)

// detectTestEngine detects the engine the tests run against with the client of the provider.
// If the engine cannot be reached Docker is assumed, so preCheckDocker reports the problem.
func detectTestEngine() {
	testEngineOnce.Do(func() {
		ctx := context.Background()

		sdkProvider := providerpkg.New("test")()
		if diags := sdkProvider.Configure(ctx, terraform.NewResourceConfigRaw(nil)); diags.HasError() {
			return
		}

		providerConfig, ok := sdkProvider.Meta().(*providerpkg.ProviderConfig)
		if !ok || providerConfig == nil {
			return
		}

		engine, err := providerConfig.Engine(ctx)
		if err != nil {
			return
		}

		testEngineIsPodman = engine.IsPodman
		testEngineHost = providerConfig.DefaultConfig.Host
	})
}

// containerCLI returns the command which runs the container CLI with the given arguments
// against the engine of the tests. The CLI is 'docker' for Docker and 'podman' for Podman
// (if it is installed) and can be overridden with 'TEST_CONTAINER_CLI'.
func containerCLI(args ...string) *exec.Cmd {
	detectTestEngine()

	return acctest.Command(acctest.ContainerCLI(testEngineIsPodman), testEngineIsPodman, testEngineHost, args...)
}
