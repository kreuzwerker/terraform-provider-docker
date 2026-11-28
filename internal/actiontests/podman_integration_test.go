package actiontests

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	sdkterraform "github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/hashicorp/terraform-plugin-testing/config"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	providerpkg "github.com/terraform-providers/terraform-provider-docker/internal/provider"
)

// The integration tests apply realistic stacks of several resources which depend on each other
// and prove that Terraform and the engine agree on them: nothing drifts after an apply, an
// update only touches the resources it has to, changes which are made behind the back of
// Terraform are detected and repaired, and the resources can be imported.
//
// They run against Docker and Podman (rootful and rootless) with the provider as it is shipped.
// The tests which cover the specifics of Podman are skipped on Docker.

const (
	stackFrontendNetwork = "tftest-stack-frontend"
	stackBackendNetwork  = "tftest-stack-backend"
	stackDBVolume        = "tftest-stack-db-data"
	stackAssetsVolume    = "tftest-stack-assets"
	stackDBContainer     = "tftest-stack-db"
	stackAppContainer    = "tftest-stack-app"
	stackWebContainer    = "tftest-stack-web"
	stackAppImage        = "tftest-stack-app"
	stackWebPort         = "18580"

	// integrationEngineTimeout is the time the engine gets to reach an expected state,
	// e.g. until the health checks of the containers of a stack pass.
	integrationEngineTimeout = 3 * time.Minute
)

// stackResources are the addresses of all resources of the three-tier stack.
var stackResources = []string{
	"docker_network.frontend",
	"docker_network.backend",
	"docker_volume.db_data",
	"docker_volume.assets",
	"docker_image.web",
	"docker_image.db",
	"docker_image.app",
	"docker_container.db",
	"docker_container.app",
	"docker_container.web",
}

// stackSettings are the variables of the three-tier stack the tests change.
type stackSettings struct {
	appVersion string
	appEnv     string
	webImage   string
	webRelease string
	webMemory  int64
}

// defaultStackSettings returns the defaults of the variables of the three-tier stack.
func defaultStackSettings() stackSettings {
	return stackSettings{
		appVersion: "v1",
		appEnv:     "staging",
		webImage:   "nginx:1.19.1",
		webRelease: "1",
		webMemory:  128,
	}
}

// variables returns the settings as the variables of the configuration of the stack.
func (s stackSettings) variables(t *testing.T) config.Variables {
	t.Helper()

	return config.Variables{
		"build_context": config.StringVariable(filepath.Join(integrationFixturesDir(t), "app")),
		"app_version":   config.StringVariable(s.appVersion),
		"app_env":       config.StringVariable(s.appEnv),
		"web_image":     config.StringVariable(s.webImage),
		"web_release":   config.StringVariable(s.webRelease),
		"web_memory":    config.IntegerVariable(s.webMemory),
	}
}

// TestAccDockerIntegration_stackNoDrift applies the three-tier stack, verifies it in the engine and
// proves that neither a second apply, nor a plan, nor a refresh of the state finds anything to change.
func TestAccDockerIntegration_stackNoDrift(t *testing.T) {
	stackConfig := loadIntegrationTestConfiguration(t, "testAccDockerIntegrationStackConfig")
	settings := defaultStackSettings()
	containerIDs := map[string]string{}

	stateChecks := resource.ComposeTestCheckFunc(
		resource.TestCheckResourceAttr("docker_network.frontend", "ipam_config.#", "1"),
		resource.TestCheckResourceAttr("docker_network.backend", "internal", "true"),
		resource.TestCheckResourceAttr("docker_volume.db_data", "name", stackDBVolume),
		resource.TestCheckResourceAttr("docker_image.app", "name", stackAppImage+":v1"),
		resource.TestMatchResourceAttr("docker_image.app", "image_id", regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)),
		resource.TestCheckResourceAttrPair("docker_container.app", "image", "docker_image.app", "image_id"),
		resource.TestCheckResourceAttrPair("docker_container.db", "image", "docker_image.db", "image_id"),
		resource.TestCheckResourceAttrPair("docker_container.web", "image", "docker_image.web", "image_id"),

		resource.TestCheckResourceAttr("docker_container.db", "restart", "unless-stopped"),
		resource.TestCheckResourceAttr("docker_container.db", "memory", "128"),
		resource.TestCheckResourceAttr("docker_container.db", "memory_swap", "256"),
		resource.TestCheckResourceAttr("docker_container.db", "cpu_shares", "512"),
		resource.TestCheckResourceAttr("docker_container.db", "networks_advanced.#", "1"),
		resource.TestCheckResourceAttr("docker_container.db", "network_data.#", "1"),
		resource.TestCheckResourceAttr("docker_container.db", "network_data.0.network_name", stackBackendNetwork),
		resource.TestCheckResourceAttr("docker_container.db", "network_data.0.ip_address", "10.95.2.10"),
		resource.TestCheckResourceAttr("docker_container.db", "volumes.#", "1"),
		resource.TestCheckResourceAttr("docker_container.db", "tmpfs.%", "1"),
		resource.TestCheckResourceAttr("docker_container.db", "tmpfs./run/redis", "rw,noexec,nosuid"),
		resource.TestCheckResourceAttr("docker_container.db", "capabilities.#", "1"),
		resource.TestCheckTypeSetElemAttr("docker_container.db", "capabilities.*.drop.*", "NET_RAW"),
		resource.TestCheckTypeSetElemAttr("docker_container.db", "capabilities.*.drop.*", "MKNOD"),
		resource.TestCheckResourceAttr("docker_container.db", "ulimit.#", "1"),
		resource.TestCheckResourceAttr("docker_container.db", "healthcheck.0.test.#", "3"),
		resource.TestCheckResourceAttr("docker_container.db", "healthcheck.0.interval", "5s"),
		resource.TestCheckResourceAttr("docker_container.db", "labels.#", "2"),

		resource.TestCheckResourceAttr("docker_container.app", "hostname", "app"),
		resource.TestCheckResourceAttr("docker_container.app", "restart", "on-failure"),
		resource.TestCheckResourceAttr("docker_container.app", "max_retry_count", "3"),
		resource.TestCheckResourceAttr("docker_container.app", "env.#", "3"),
		resource.TestCheckTypeSetElemAttr("docker_container.app", "env.*", "APP_ENV=staging"),
		resource.TestCheckResourceAttr("docker_container.app", "networks_advanced.#", "2"),
		resource.TestCheckResourceAttr("docker_container.app", "network_data.#", "2"),
		resource.TestCheckResourceAttr("docker_container.app", "mounts.#", "2"),
		resource.TestCheckResourceAttr("docker_container.app", "upload.#", "2"),
		resource.TestCheckResourceAttr("docker_container.app", "ports.#", "1"),
		resource.TestCheckResourceAttr("docker_container.app", "ports.0.internal", "8080"),
		resource.TestCheckResourceAttrSet("docker_container.app", "ports.0.external"),
		resource.TestCheckTypeSetElemAttr("docker_container.app", "capabilities.*.add.*", "NET_ADMIN"),
		resource.TestCheckTypeSetElemAttr("docker_container.app", "capabilities.*.drop.*", "MKNOD"),

		resource.TestCheckResourceAttr("docker_container.web", "restart", "always"),
		resource.TestCheckResourceAttr("docker_container.web", "memory", "128"),
		resource.TestCheckResourceAttr("docker_container.web", "memory_swap", "256"),
		resource.TestCheckResourceAttr("docker_container.web", "ports.#", "1"),
		resource.TestCheckResourceAttr("docker_container.web", "ports.0.internal", "80"),
		resource.TestCheckResourceAttr("docker_container.web", "ports.0.external", stackWebPort),
		resource.TestCheckResourceAttr("docker_container.web", "ports.0.ip", "127.0.0.1"),
		resource.TestCheckResourceAttr("docker_container.web", "network_data.#", "1"),
		resource.TestCheckResourceAttr("docker_container.web", "network_data.0.network_name", stackFrontendNetwork),
		resource.TestCheckResourceAttr("docker_container.web", "volumes.#", "1"),
	)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheckDocker(t) },
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		CheckDestroy:             testCheckStackDestroyed(t),
		Steps: []resource.TestStep{
			{
				Config:          stackConfig,
				ConfigVariables: settings.variables(t),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             expectStackActions(stackActionsForAll(plancheck.ResourceActionCreate)),
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeTestCheckFunc(
					stateChecks,
					testCheckStackInEngine(t, settings),
					testRememberStackContainers(t, containerIDs),
				),
			},
			{
				// the second apply of the same configuration has nothing to do
				Config:          stackConfig,
				ConfigVariables: settings.variables(t),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply:             []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeTestCheckFunc(
					stateChecks,
					testCheckStackContainersReplaced(t, containerIDs),
				),
			},
			{
				Config:          stackConfig,
				ConfigVariables: settings.variables(t),
				PlanOnly:        true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPreRefresh:  []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// the state is read from the engine again
				RefreshState: true,
				RefreshPlanChecks: resource.RefreshPlanChecks{
					PostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: stateChecks,
			},
			{
				Config:          stackConfig,
				ConfigVariables: settings.variables(t),
				PlanOnly:        true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// nothing was touched by the plans and the refresh
				Config:          stackConfig,
				ConfigVariables: settings.variables(t),
				Check: resource.ComposeTestCheckFunc(
					testCheckStackContainersReplaced(t, containerIDs),
					testCheckStackInEngine(t, settings),
				),
			},
		},
	})
}

// TestAccDockerIntegration_stackUpdate changes one setting of the three-tier stack after the other
// and proves that the plan only replaces or updates the resources which are affected by the change,
// that the other containers keep running untouched and that the stack works after every change.
func TestAccDockerIntegration_stackUpdate(t *testing.T) {
	stackConfig := loadIntegrationTestConfiguration(t, "testAccDockerIntegrationStackConfig")
	settings := defaultStackSettings()
	containerIDs := map[string]string{}

	// updateStep changes the settings and expects the given actions for the resources and
	// 'no-op' for all other resources of the stack.
	updateStep := func(change func(*stackSettings), actions func() map[string]plancheck.ResourceActionType, replacedContainers func() []string) resource.TestStep {
		change(&settings)
		stepSettings := settings

		return resource.TestStep{
			Config:          stackConfig,
			ConfigVariables: stepSettings.variables(t),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             expectStackActions(actions),
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: resource.ComposeTestCheckFunc(
				testCheckStackInEngine(t, stepSettings),
				func(state *terraform.State) error {
					return testCheckStackContainersReplaced(t, containerIDs, replacedContainers()...)(state)
				},
			),
		}
	}
	actions := func(actions map[string]plancheck.ResourceActionType) func() map[string]plancheck.ResourceActionType {
		return func() map[string]plancheck.ResourceActionType { return actions }
	}
	replaced := func(containers ...string) func() []string {
		return func() []string { return containers }
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheckDocker(t) },
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		CheckDestroy:             testCheckStackDestroyed(t),
		Steps: []resource.TestStep{
			{
				Config:          stackConfig,
				ConfigVariables: settings.variables(t),
				Check: resource.ComposeTestCheckFunc(
					testCheckStackInEngine(t, settings),
					testRememberStackContainers(t, containerIDs),
				),
			},
			// a label of a container: only this container is replaced
			updateStep(
				func(s *stackSettings) { s.webRelease = "2" },
				actions(map[string]plancheck.ResourceActionType{
					"docker_container.web": plancheck.ResourceActionReplace,
				}),
				replaced(stackWebContainer),
			),
			// the environment of a container in the middle of the dependencies:
			// neither the database it depends on nor the web server which depends on it are touched
			updateStep(
				func(s *stackSettings) { s.appEnv = "production" },
				actions(map[string]plancheck.ResourceActionType{
					"docker_container.app": plancheck.ResourceActionReplace,
				}),
				replaced(stackAppContainer),
			),
			// the tag of the image which is built: the image and its container are replaced
			updateStep(
				func(s *stackSettings) { s.appVersion = "v2" },
				actions(map[string]plancheck.ResourceActionType{
					"docker_image.app":     plancheck.ResourceActionReplace,
					"docker_container.app": plancheck.ResourceActionReplace,
				}),
				replaced(stackAppContainer),
			),
			// the tag of an image which is pulled: the image and its container are replaced
			updateStep(
				func(s *stackSettings) { s.webImage = "nginx:1.21.4" },
				actions(map[string]plancheck.ResourceActionType{
					"docker_image.web":     plancheck.ResourceActionReplace,
					"docker_container.web": plancheck.ResourceActionReplace,
				}),
				replaced(stackWebContainer),
			),
			// the memory limit of a container is changed in place, if the engine is able to
			updateStep(
				func(s *stackSettings) { s.webMemory = 192 },
				func() map[string]plancheck.ResourceActionType {
					if integrationContainerUpdateReplaces(t) {
						return map[string]plancheck.ResourceActionType{"docker_container.web": plancheck.ResourceActionReplace}
					}
					return map[string]plancheck.ResourceActionType{"docker_container.web": plancheck.ResourceActionUpdate}
				},
				func() []string {
					if integrationContainerUpdateReplaces(t) {
						return []string{stackWebContainer}
					}
					return nil
				},
			),
			{
				// and nothing is left to do after all the changes
				Config:          stackConfig,
				ConfigVariables: settings.variables(t),
				PlanOnly:        true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// TestAccDockerIntegration_stackDrift changes the three-tier stack behind the back of Terraform with
// the API of the engine and proves that the next plan detects exactly what has changed and that
// applying it repairs the stack, so the plan is empty again.
func TestAccDockerIntegration_stackDrift(t *testing.T) {
	ctx := context.Background()
	stackConfig := loadIntegrationTestConfiguration(t, "testAccDockerIntegrationStackConfig")
	settings := defaultStackSettings()
	containerIDs := map[string]string{}

	removeContainer := func(name string) {
		if err := integrationClient(t).ContainerRemove(ctx, name, container.RemoveOptions{Force: true}); err != nil {
			t.Fatalf("failed to remove the container %s: %s", name, err)
		}
	}

	// repairStep changes the stack with the engine API and expects the given actions for
	// the resources and 'no-op' for all other resources of the stack.
	repairStep := func(drift func(), actions map[string]plancheck.ResourceActionType, replacedContainers ...string) resource.TestStep {
		return resource.TestStep{
			PreConfig:       drift,
			Config:          stackConfig,
			ConfigVariables: settings.variables(t),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: append(
					[]plancheck.PlanCheck{plancheck.ExpectNonEmptyPlan()},
					expectStackActions(func() map[string]plancheck.ResourceActionType { return actions })...,
				),
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: resource.ComposeTestCheckFunc(
				testCheckStackInEngine(t, settings),
				testCheckStackContainersReplaced(t, containerIDs, replacedContainers...),
			),
		}
	}

	// A stopped container is started again on Podman. Docker does not report the published
	// ports of a stopped container, so the provider replaces a container with published ports.
	stoppedContainerAction := plancheck.ResourceActionReplace
	stoppedContainerReplaced := []string{stackWebContainer}
	if isPodmanEngine() {
		stoppedContainerAction = plancheck.ResourceActionUpdate
		stoppedContainerReplaced = nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheckDocker(t) },
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		CheckDestroy:             testCheckStackDestroyed(t),
		Steps: []resource.TestStep{
			{
				Config:          stackConfig,
				ConfigVariables: settings.variables(t),
				Check: resource.ComposeTestCheckFunc(
					testCheckStackInEngine(t, settings),
					testRememberStackContainers(t, containerIDs),
				),
			},
			{
				// a container is stopped: refreshing the state is enough to detect it
				PreConfig: func() {
					if err := integrationClient(t).ContainerStop(ctx, stackWebContainer, container.StopOptions{}); err != nil {
						t.Fatalf("failed to stop the container %s: %s", stackWebContainer, err)
					}
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				RefreshPlanChecks: resource.RefreshPlanChecks{
					PostRefresh: expectStackActions(func() map[string]plancheck.ResourceActionType {
						return map[string]plancheck.ResourceActionType{"docker_container.web": stoppedContainerAction}
					}),
				},
				Check: resource.TestCheckResourceAttr("docker_container.web", "must_run", "false"),
			},
			// ... and it runs again
			repairStep(
				func() {},
				map[string]plancheck.ResourceActionType{"docker_container.web": stoppedContainerAction},
				stoppedContainerReplaced...,
			),
			// a container in the middle of the dependencies is removed: only this container is created
			repairStep(
				func() { removeContainer(stackAppContainer) },
				map[string]plancheck.ResourceActionType{"docker_container.app": plancheck.ResourceActionCreate},
				stackAppContainer,
			),
			// a container is disconnected from one of its networks: it is replaced
			repairStep(
				func() {
					if err := integrationClient(t).NetworkDisconnect(ctx, stackBackendNetwork, stackAppContainer, true); err != nil {
						t.Fatalf("failed to disconnect the container %s from the network %s: %s", stackAppContainer, stackBackendNetwork, err)
					}
				},
				map[string]plancheck.ResourceActionType{"docker_container.app": plancheck.ResourceActionReplace},
				stackAppContainer,
			),
			// a container is connected to a network it is not configured for: it is replaced
			repairStep(
				func() {
					if err := integrationClient(t).NetworkConnect(ctx, stackFrontendNetwork, stackDBContainer, nil); err != nil {
						t.Fatalf("failed to connect the container %s to the network %s: %s", stackDBContainer, stackFrontendNetwork, err)
					}
				},
				map[string]plancheck.ResourceActionType{"docker_container.db": plancheck.ResourceActionReplace},
				stackDBContainer,
			),
			// a volume is deleted together with the container which uses it
			repairStep(
				func() {
					removeContainer(stackDBContainer)
					if err := integrationClient(t).VolumeRemove(ctx, stackDBVolume, true); err != nil {
						t.Fatalf("failed to remove the volume %s: %s", stackDBVolume, err)
					}
				},
				map[string]plancheck.ResourceActionType{
					"docker_volume.db_data": plancheck.ResourceActionCreate,
					"docker_container.db":   plancheck.ResourceActionCreate,
				},
				stackDBContainer,
			),
			// an image is deleted together with its container
			repairStep(
				func() {
					removeContainer(stackAppContainer)
					if _, err := integrationClient(t).ImageRemove(ctx, stackAppImage+":"+settings.appVersion, image.RemoveOptions{Force: true}); err != nil {
						t.Fatalf("failed to remove the image %s: %s", stackAppImage, err)
					}
				},
				map[string]plancheck.ResourceActionType{
					"docker_image.app":     plancheck.ResourceActionCreate,
					"docker_container.app": plancheck.ResourceActionCreate,
				},
				stackAppContainer,
			),
			// a network is deleted together with the containers which are connected to it
			repairStep(
				func() {
					removeContainer(stackWebContainer)
					removeContainer(stackAppContainer)
					if err := integrationClient(t).NetworkRemove(ctx, stackFrontendNetwork); err != nil {
						t.Fatalf("failed to remove the network %s: %s", stackFrontendNetwork, err)
					}
				},
				map[string]plancheck.ResourceActionType{
					"docker_network.frontend": plancheck.ResourceActionCreate,
					"docker_container.app":    plancheck.ResourceActionCreate,
					"docker_container.web":    plancheck.ResourceActionCreate,
				},
				stackAppContainer, stackWebContainer,
			),
			{
				// and nothing is left to do after all the repairs
				Config:          stackConfig,
				ConfigVariables: settings.variables(t),
				PlanOnly:        true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// TestAccDockerIntegration_stackImport imports the key resources of the three-tier stack and
// proves that the imported state is the state Terraform has after it created them.
func TestAccDockerIntegration_stackImport(t *testing.T) {
	stackConfig := loadIntegrationTestConfiguration(t, "testAccDockerIntegrationStackConfig")
	settings := defaultStackSettings()

	containerImportStateVerifyIgnore := func() []string {
		ignore := []string{
			// the attributes which only exist in the configuration
			"attach",
			"container_logs",
			"container_read_refresh_timeout_milliseconds",
			"destroy_grace_seconds",
			"logs",
			"must_run",
			"remove_volumes",
			"rm",
			"start",
			"upload",
			"wait",
			"wait_timeout",
			// the attributes the provider only reads from the engine if they are configured,
			// as the engine adds the settings of the image and its own defaults to them
			"capabilities",
			"env",
			"labels",
			"networks_advanced",
			"ports",
			"ulimit",
			"volumes",
		}
		if isPodmanEngine() {
			// Podman reports the ID of the image instead of the configured reference, derives
			// the swap limit from the memory limit and adds its default options to tmpfs mounts
			ignore = append(ignore, "image", "memory_swap", "tmpfs")
		}
		return ignore
	}

	importStep := func(resourceName string, importStateVerifyIgnore []string) resource.TestStep {
		return resource.TestStep{
			ImportStateVerifyIgnore: importStateVerifyIgnore,
			ConfigVariables:         settings.variables(t),
			ResourceName:            resourceName,
			ImportState:             true,
			ImportStateVerify:       true,
			ImportStateCheck: func(states []*terraform.InstanceState) error {
				if len(states) != 1 {
					return fmt.Errorf("expected the import of %s to return 1 resource, got %d", resourceName, len(states))
				}
				return nil
			},
		}
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheckDocker(t) },
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		CheckDestroy:             testCheckStackDestroyed(t),
		Steps: []resource.TestStep{
			{
				Config:          stackConfig,
				ConfigVariables: settings.variables(t),
				Check:           testCheckStackInEngine(t, settings),
			},
			importStep("docker_network.frontend", nil),
			importStep("docker_volume.db_data", nil),
			importStep("docker_volume.assets", nil),
			importStep("docker_container.db", containerImportStateVerifyIgnore()),
			importStep("docker_container.web", containerImportStateVerifyIgnore()),
			{
				// the imports did not touch the stack
				Config:          stackConfig,
				ConfigVariables: settings.variables(t),
				PlanOnly:        true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// TestAccDockerIntegration_podmanStack covers what is specific to Podman in a stack: a network option
// in the spelling of Podman, a generated gateway, a fully qualified image name and a container which
// joins the network namespace of another one by its name. Its drift is caused with the native API
// of Podman, and resources Podman does not support are rejected without touching the stack.
func TestAccDockerIntegration_podmanStack(t *testing.T) {
	ctx := context.Background()
	stackConfig := loadIntegrationTestConfiguration(t, "testAccDockerIntegrationPodmanStackConfig")

	const (
		networkName   = "tftest-podstack-network"
		mainContainer = "tftest-podstack-main"
		sidecar       = "tftest-podstack-sidecar"
	)
	podmanStackResources := []string{
		"docker_network.pod",
		"docker_volume.data",
		"docker_image.busybox",
		"docker_container.main",
		"docker_container.sidecar",
	}
	expectActions := func(actions map[string]plancheck.ResourceActionType) []plancheck.PlanCheck {
		planChecks := make([]plancheck.PlanCheck, 0, len(podmanStackResources))
		for _, address := range podmanStackResources {
			action, ok := actions[address]
			if !ok {
				action = plancheck.ResourceActionNoop
			}
			planChecks = append(planChecks, plancheck.ExpectResourceAction(address, action))
		}
		return planChecks
	}

	engineChecks := func(*terraform.State) error {
		cli := integrationClient(t)

		// the options of the network arrived in the network backend of Podman
		body, err := integrationLibpodRequest(ctx, t, http.MethodGet, "/networks/"+networkName+"/json")
		if err != nil {
			return err
		}
		for _, expected := range []string{`"mtu":"1400"`, `"dns_enabled":true`, `"subnet":"10.95.3.0/24"`} {
			if !strings.Contains(strings.ReplaceAll(body, " ", ""), expected) {
				return fmt.Errorf("expected the network %s to have %s, got %s", networkName, expected, body)
			}
		}

		for _, name := range []string{mainContainer, sidecar} {
			inspect, err := cli.ContainerInspect(ctx, name)
			if err != nil {
				return fmt.Errorf("failed to inspect the container %s: %w", name, err)
			}
			if !inspect.State.Running {
				return fmt.Errorf("expected the container %s to run, it is %s", name, inspect.State.Status)
			}
		}

		// the sidecar shares the network namespace of the main container
		return integrationEventually(func() error {
			output, err := integrationExec(ctx, cli, sidecar, "wget", "-q", "-T", "5", "-O", "-", "http://127.0.0.1:8080/state")
			if err != nil {
				return err
			}
			if strings.TrimSpace(output) != "ready" {
				return fmt.Errorf("expected the sidecar to reach the main container, got '%s'", output)
			}
			return nil
		})
	}

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			preCheckDocker(t)
			skipIfNotPodman(t)
		},
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		CheckDestroy: func(*terraform.State) error {
			return testCheckEngineObjectsAbsent(t, []string{mainContainer, sidecar}, []string{networkName}, []string{"tftest-podstack-data"})
		},
		Steps: []resource.TestStep{
			{
				Config: stackConfig,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("docker_network.pod", "options.mtu", "1400"),
					resource.TestCheckResourceAttr("docker_image.busybox", "name", "docker.io/library/busybox:1.35.0"),
					resource.TestCheckResourceAttr("docker_container.main", "image", "docker.io/library/busybox:1.35.0"),
					resource.TestCheckResourceAttr("docker_container.sidecar", "network_mode", "container:"+mainContainer),
					engineChecks,
				),
			},
			{
				// the gateway Podman generated is read into the state and causes no diff
				RefreshState: true,
				RefreshPlanChecks: resource.RefreshPlanChecks{
					PostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckTypeSetElemNestedAttrs("docker_network.pod", "ipam_config.*", map[string]string{
						"subnet":  "10.95.3.0/24",
						"gateway": "10.95.3.1",
					}),
					resource.TestCheckResourceAttr("docker_container.sidecar", "network_mode", "container:"+mainContainer),
				),
			},
			{
				// ... so the imported network equals the state
				ResourceName:      "docker_network.pod",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config:   stackConfig,
				PlanOnly: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// a resource Podman does not support fails the plan, the stack is not touched
				Config: stackConfig + `
resource "docker_service" "unsupported" {
  name = "tftest-podstack-service"

  task_spec {
    container_spec {
      image = docker_image.busybox.name
    }
  }
}
`,
				ExpectError: regexp.MustCompile(`(?s)docker_service\s+is\s+not\s+supported\s+when\s+the\s+provider\s+is\s+connected\s+to\s+Podman`),
			},
			{
				Config:   stackConfig,
				PlanOnly: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// 'podman network rm --force' removes the network together with its containers
				PreConfig: func() {
					if err := integrationClient(t).ContainerRemove(ctx, sidecar, container.RemoveOptions{Force: true}); err != nil {
						t.Fatalf("failed to remove the container %s: %s", sidecar, err)
					}
					if _, err := integrationLibpodRequest(ctx, t, http.MethodDelete, "/networks/"+networkName+"?force=true"); err != nil {
						t.Fatalf("failed to remove the network %s: %s", networkName, err)
					}
				},
				Config: stackConfig,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: expectActions(map[string]plancheck.ResourceActionType{
						"docker_network.pod":       plancheck.ResourceActionCreate,
						"docker_container.main":    plancheck.ResourceActionCreate,
						"docker_container.sidecar": plancheck.ResourceActionCreate,
					}),
					PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: engineChecks,
			},
		},
	})
}

// /////////
// HELPERS
// /////////

var (
	// integrationProviderOnce guards the configuration of the provider the checks use.
	integrationProviderOnce sync.Once
	// integrationProvider is the configuration of a provider which is configured like
	// the provider under test, its client is used to verify and to change the engine.
	integrationProvider *providerpkg.ProviderConfig
	// integrationProviderErr is the error of the configuration of the provider.
	integrationProviderErr error
)

// integrationProviderConfig returns the configuration of a provider which is configured
// from the environment, like the provider under test.
func integrationProviderConfig(t *testing.T) *providerpkg.ProviderConfig {
	t.Helper()

	integrationProviderOnce.Do(func() {
		sdkProvider := providerpkg.New("test")()
		if diags := sdkProvider.Configure(context.Background(), sdkterraform.NewResourceConfigRaw(nil)); diags.HasError() {
			integrationProviderErr = fmt.Errorf("failed to configure the provider: %v", diags)
			return
		}

		providerConfig, ok := sdkProvider.Meta().(*providerpkg.ProviderConfig)
		if !ok || providerConfig == nil {
			integrationProviderErr = fmt.Errorf("unexpected configuration of the provider: %T", sdkProvider.Meta())
			return
		}
		integrationProvider = providerConfig
	})
	if integrationProviderErr != nil {
		t.Fatal(integrationProviderErr)
	}

	return integrationProvider
}

// integrationClient returns the API client of the provider for the engine of the tests.
func integrationClient(t *testing.T) *client.Client {
	t.Helper()

	cli, err := integrationProviderConfig(t).MakeClient(context.Background(), nil)
	if err != nil {
		t.Fatalf("failed to create Docker client: %s", err)
	}

	return cli
}

// isPodmanEngine returns true if the tests run against Podman instead of Docker.
func isPodmanEngine() bool {
	detectTestEngine()

	return testEngineIsPodman
}

// skipIfNotPodman skips the test unless it runs against Podman.
// It must be called in the 'PreCheck' of a test, so no engine is needed to skip it.
func skipIfNotPodman(t *testing.T) {
	t.Helper()

	if !isPodmanEngine() {
		t.Skip("Skipping test: it only applies to Podman")
	}
}

// integrationRootlessPodman returns true if the tests run against rootless Podman.
func integrationRootlessPodman(t *testing.T) bool {
	t.Helper()

	if !isPodmanEngine() {
		return false
	}

	info, err := integrationClient(t).Info(context.Background())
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

// integrationContainerUpdateReplaces returns true if the engine cannot change the resource limits
// of a running container, so the provider has to replace it: Podman has the endpoint since version 5.
func integrationContainerUpdateReplaces(t *testing.T) bool {
	t.Helper()

	if !isPodmanEngine() {
		return false
	}

	podmanVersion := integrationProviderConfig(t).PodmanVersion(context.Background())
	major, err := strconv.Atoi(strings.SplitN(podmanVersion, ".", 2)[0])
	if err != nil {
		t.Fatalf("failed to parse the version of Podman '%s': %s", podmanVersion, err)
	}

	return major < 5
}

// integrationFixturesDir returns the directory of the configurations of the integration tests.
func integrationFixturesDir(t *testing.T) string {
	t.Helper()

	workingDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to get current working directory: %v", err)
	}

	return filepath.Join(workingDir, "..", "..", "testdata", "resources", "integration")
}

// loadIntegrationTestConfiguration loads the configuration of an integration test, by
// convention from 'testdata/resources/integration/<testName>.tf'.
func loadIntegrationTestConfiguration(t *testing.T, testName string) string {
	t.Helper()

	configurationPath := filepath.Join(integrationFixturesDir(t), testName+".tf")
	configurationContent, err := os.ReadFile(configurationPath)
	if err != nil {
		t.Fatalf("failed to read test configuration at %q: %v", configurationPath, err)
	}

	return string(configurationContent)
}

// lazyPlanCheck is a plan check which is only built when the plan is checked. The checks
// of a test are declared before the engine is known, which some expectations depend on.
type lazyPlanCheck struct {
	planCheck func() plancheck.PlanCheck
}

func (c lazyPlanCheck) CheckPlan(ctx context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	c.planCheck().CheckPlan(ctx, req, resp)
}

// stackActionsForAll returns the given action for all resources of the three-tier stack.
func stackActionsForAll(action plancheck.ResourceActionType) func() map[string]plancheck.ResourceActionType {
	return func() map[string]plancheck.ResourceActionType {
		actions := make(map[string]plancheck.ResourceActionType, len(stackResources))
		for _, address := range stackResources {
			actions[address] = action
		}
		return actions
	}
}

// expectStackActions returns the plan checks which expect the given actions for the resources
// of the three-tier stack and 'no-op' for every resource without an action. Every resource is
// checked, so a plan which touches more than expected fails as well.
func expectStackActions(actions func() map[string]plancheck.ResourceActionType) []plancheck.PlanCheck {
	planChecks := make([]plancheck.PlanCheck, 0, len(stackResources))
	for _, address := range stackResources {
		planChecks = append(planChecks, lazyPlanCheck{planCheck: func() plancheck.PlanCheck {
			action, ok := actions()[address]
			if !ok {
				action = plancheck.ResourceActionNoop
			}
			return plancheck.ExpectResourceAction(address, action)
		}})
	}

	return planChecks
}

// integrationEventually retries the check until it passes or the engine timeout is over.
func integrationEventually(check func() error) error {
	deadline := time.Now().Add(integrationEngineTimeout)
	for {
		err := check()
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("gave up after %s: %w", integrationEngineTimeout, err)
		}
		time.Sleep(2 * time.Second)
	}
}

// integrationExec runs the command in the container and returns its output.
// It fails if the command does not exit with 0.
func integrationExec(ctx context.Context, cli *client.Client, containerName string, command ...string) (string, error) {
	execution, err := cli.ContainerExecCreate(ctx, containerName, container.ExecOptions{
		Cmd:          command,
		AttachStdout: true,
		AttachStderr: true,
	})
	if err != nil {
		return "", fmt.Errorf("failed to create the exec of %q in the container %s: %w", command, containerName, err)
	}

	attached, err := cli.ContainerExecAttach(ctx, execution.ID, container.ExecAttachOptions{})
	if err != nil {
		return "", fmt.Errorf("failed to run %q in the container %s: %w", command, containerName, err)
	}
	defer attached.Close()

	var stdout, stderr bytes.Buffer
	if _, err := stdcopy.StdCopy(&stdout, &stderr, attached.Reader); err != nil {
		return "", fmt.Errorf("failed to read the output of %q in the container %s: %w", command, containerName, err)
	}

	inspect, err := cli.ContainerExecInspect(ctx, execution.ID)
	if err != nil {
		return "", fmt.Errorf("failed to inspect the exec of %q in the container %s: %w", command, containerName, err)
	}
	if inspect.ExitCode != 0 {
		return stdout.String(), fmt.Errorf("%q in the container %s exited with %d: %s%s", command, containerName, inspect.ExitCode, stdout.String(), stderr.String())
	}

	return stdout.String(), nil
}

// integrationLibpodRequest sends a request to the native (libpod) API of Podman with the
// connection of the API client of the provider and returns the body of a successful response.
func integrationLibpodRequest(ctx context.Context, t *testing.T, method string, pathAndQuery string) (string, error) {
	t.Helper()

	dial := integrationClient(t).Dialer()
	httpClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _ string, _ string) (net.Conn, error) {
				return dial(ctx)
			},
			DisableKeepAlives: true,
		},
	}

	podmanVersion := regexp.MustCompile(`^[0-9]+(\.[0-9]+)*`).FindString(integrationProviderConfig(t).PodmanVersion(ctx))
	request, err := http.NewRequestWithContext(ctx, method, "http://podman/v"+podmanVersion+"/libpod"+pathAndQuery, nil)
	if err != nil {
		return "", err
	}

	response, err := httpClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("failed to send the Podman API request %s %s: %w", method, pathAndQuery, err)
	}
	defer response.Body.Close() //nolint:errcheck

	body, err := io.ReadAll(response.Body)
	if err != nil {
		return "", fmt.Errorf("failed to read the Podman API response of %s %s: %w", method, pathAndQuery, err)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return "", fmt.Errorf("the Podman API request %s %s failed with status %d: %s", method, pathAndQuery, response.StatusCode, body)
	}

	return string(body), nil
}

// testRememberStackContainers stores the IDs of the containers of the three-tier stack.
func testRememberStackContainers(t *testing.T, containerIDs map[string]string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ctx := context.Background()
		cli := integrationClient(t)

		for _, name := range []string{stackDBContainer, stackAppContainer, stackWebContainer} {
			inspect, err := cli.ContainerInspect(ctx, name)
			if err != nil {
				return fmt.Errorf("failed to inspect the container %s: %w", name, err)
			}
			containerIDs[name] = inspect.ID
		}

		return nil
	}
}

// testCheckStackContainersReplaced checks in the engine that exactly the given containers of the
// three-tier stack were replaced since their IDs were stored, and stores the IDs they have now.
func testCheckStackContainersReplaced(t *testing.T, containerIDs map[string]string, replacedContainers ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ctx := context.Background()
		cli := integrationClient(t)

		for _, name := range []string{stackDBContainer, stackAppContainer, stackWebContainer} {
			inspect, err := cli.ContainerInspect(ctx, name)
			if err != nil {
				return fmt.Errorf("failed to inspect the container %s: %w", name, err)
			}

			expectReplaced := false
			for _, replacedContainer := range replacedContainers {
				expectReplaced = expectReplaced || replacedContainer == name
			}
			if replaced := inspect.ID != containerIDs[name]; replaced != expectReplaced {
				return fmt.Errorf("expected the container %s to be replaced: %t, but its ID was %s and is %s", name, expectReplaced, containerIDs[name], inspect.ID)
			}
			containerIDs[name] = inspect.ID
		}

		return nil
	}
}

// testCheckStackDestroyed checks that nothing of the three-tier stack is left in the engine.
func testCheckStackDestroyed(t *testing.T) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ctx := context.Background()
		cli := integrationClient(t)

		// the image which was built is removed, the images which were pulled are kept
		images, err := cli.ImageList(ctx, image.ListOptions{})
		if err != nil {
			return fmt.Errorf("failed to list the images: %w", err)
		}
		for _, summary := range images {
			for _, tag := range summary.RepoTags {
				if strings.Contains(tag, stackAppImage+":") {
					return fmt.Errorf("the image %s still exists", tag)
				}
			}
		}

		return testCheckEngineObjectsAbsent(t,
			[]string{stackDBContainer, stackAppContainer, stackWebContainer},
			[]string{stackFrontendNetwork, stackBackendNetwork},
			[]string{stackDBVolume, stackAssetsVolume},
		)
	}
}

// testCheckEngineObjectsAbsent checks that the engine has none of the given containers, networks and volumes.
func testCheckEngineObjectsAbsent(t *testing.T, containers []string, networks []string, volumes []string) error {
	ctx := context.Background()
	cli := integrationClient(t)

	for _, name := range containers {
		if _, err := cli.ContainerInspect(ctx, name); !errdefs.IsNotFound(err) {
			return fmt.Errorf("expected the container %s to be removed, got error: %v", name, err)
		}
	}
	for _, name := range networks {
		if _, err := cli.NetworkInspect(ctx, name, network.InspectOptions{}); !errdefs.IsNotFound(err) {
			return fmt.Errorf("expected the network %s to be removed, got error: %v", name, err)
		}
	}
	for _, name := range volumes {
		if _, err := cli.VolumeInspect(ctx, name); !errdefs.IsNotFound(err) {
			return fmt.Errorf("expected the volume %s to be removed, got error: %v", name, err)
		}
	}

	return nil
}

// testCheckStackInEngine verifies the three-tier stack with the API of the engine: the networks and
// volumes exist as configured, the containers run the right images with the configured settings, are
// healthy, are connected to the right networks and reach each other by their aliases (and only the
// containers they share a network with).
func testCheckStackInEngine(t *testing.T, settings stackSettings) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ctx := context.Background()
		cli := integrationClient(t)

		// networks
		for name, expected := range map[string]struct {
			subnet   string
			internal bool
		}{
			stackFrontendNetwork: {subnet: "10.95.1.0/24"},
			stackBackendNetwork:  {subnet: "10.95.2.0/24", internal: true},
		} {
			inspect, err := cli.NetworkInspect(ctx, name, network.InspectOptions{})
			if err != nil {
				return fmt.Errorf("failed to inspect the network %s: %w", name, err)
			}
			if inspect.Internal != expected.internal {
				return fmt.Errorf("expected the network %s to be internal: %t, got %t", name, expected.internal, inspect.Internal)
			}
			foundSubnet := false
			for _, ipamConfig := range inspect.IPAM.Config {
				foundSubnet = foundSubnet || ipamConfig.Subnet == expected.subnet
			}
			if !foundSubnet {
				return fmt.Errorf("expected the network %s to have the subnet %s, got %v", name, expected.subnet, inspect.IPAM.Config)
			}
			if inspect.Labels["com.example.stack"] != "tftest-stack" {
				return fmt.Errorf("expected the network %s to have the label of the stack, got %v", name, inspect.Labels)
			}
		}

		// volumes
		for _, name := range []string{stackDBVolume, stackAssetsVolume} {
			if _, err := cli.VolumeInspect(ctx, name); err != nil {
				return fmt.Errorf("failed to inspect the volume %s: %w", name, err)
			}
		}

		// containers
		type expectedContainer struct {
			image         string
			networks      map[string]string // name of the network => static IPv4 address, if any
			env           []string
			labels        map[string]string
			memory        int64
			restartPolicy container.RestartPolicyMode
			mounts        map[string]string // destination => name of the volume
		}
		expectedContainers := map[string]expectedContainer{
			stackDBContainer: {
				image:         "redis:7-alpine",
				networks:      map[string]string{stackBackendNetwork: "10.95.2.10"},
				env:           []string{"STACK_TIER=db"},
				labels:        map[string]string{"com.example.stack": "tftest-stack", "com.example.tier": "db"},
				memory:        128,
				restartPolicy: container.RestartPolicyUnlessStopped,
				mounts:        map[string]string{"/data": stackDBVolume},
			},
			stackAppContainer: {
				image:         stackAppImage + ":" + settings.appVersion,
				networks:      map[string]string{stackFrontendNetwork: "10.95.1.20", stackBackendNetwork: "10.95.2.20"},
				env:           []string{"APP_ENV=" + settings.appEnv, "DB_HOST=db", "DB_PORT=6379", "APP_VERSION=" + settings.appVersion},
				labels:        map[string]string{"com.example.stack": "tftest-stack", "com.example.tier": "app"},
				memory:        64,
				restartPolicy: container.RestartPolicyOnFailure,
				mounts:        map[string]string{"/www/assets": stackAssetsVolume},
			},
			stackWebContainer: {
				image:         settings.webImage,
				networks:      map[string]string{stackFrontendNetwork: ""},
				env:           []string{"NGINX_ENTRYPOINT_QUIET_LOGS=1"},
				labels:        map[string]string{"com.example.stack": "tftest-stack", "com.example.release": settings.webRelease},
				memory:        settings.webMemory,
				restartPolicy: container.RestartPolicyAlways,
				mounts:        map[string]string{"/usr/share/nginx/html/assets": stackAssetsVolume},
			},
		}

		for name, expected := range expectedContainers {
			inspect, err := cli.ContainerInspect(ctx, name)
			if err != nil {
				return fmt.Errorf("failed to inspect the container %s: %w", name, err)
			}
			if !inspect.State.Running {
				return fmt.Errorf("expected the container %s to run, it is %s", name, inspect.State.Status)
			}

			expectedImage, err := cli.ImageInspect(ctx, expected.image)
			if err != nil {
				return fmt.Errorf("failed to inspect the image %s: %w", expected.image, err)
			}
			if strings.TrimPrefix(inspect.Image, "sha256:") != strings.TrimPrefix(expectedImage.ID, "sha256:") {
				return fmt.Errorf("expected the container %s to run the image %s (%s), got %s", name, expected.image, expectedImage.ID, inspect.Image)
			}

			if len(inspect.NetworkSettings.Networks) != len(expected.networks) {
				return fmt.Errorf("expected the container %s to be connected to %d networks, got %v", name, len(expected.networks), inspect.NetworkSettings.Networks)
			}
			for networkName, ipAddress := range expected.networks {
				endpoint, ok := inspect.NetworkSettings.Networks[networkName]
				if !ok || endpoint == nil {
					return fmt.Errorf("expected the container %s to be connected to the network %s, got %v", name, networkName, inspect.NetworkSettings.Networks)
				}
				if ipAddress != "" && endpoint.IPAddress != ipAddress {
					return fmt.Errorf("expected the container %s to have the address %s in the network %s, got %s", name, ipAddress, networkName, endpoint.IPAddress)
				}
			}

			for _, env := range expected.env {
				found := false
				for _, actual := range inspect.Config.Env {
					found = found || actual == env
				}
				if !found {
					return fmt.Errorf("expected the container %s to have the environment variable %s, got %v", name, env, inspect.Config.Env)
				}
			}
			for label, value := range expected.labels {
				if inspect.Config.Labels[label] != value {
					return fmt.Errorf("expected the container %s to have the label %s=%s, got %v", name, label, value, inspect.Config.Labels)
				}
			}

			if inspect.HostConfig.Memory != expected.memory*1024*1024 {
				return fmt.Errorf("expected the container %s to have a memory limit of %d MB, got %d bytes", name, expected.memory, inspect.HostConfig.Memory)
			}
			if inspect.HostConfig.RestartPolicy.Name != expected.restartPolicy {
				return fmt.Errorf("expected the container %s to have the restart policy %s, got %s", name, expected.restartPolicy, inspect.HostConfig.RestartPolicy.Name)
			}

			for destination, volumeName := range expected.mounts {
				found := false
				for _, mountPoint := range inspect.Mounts {
					found = found || (mountPoint.Destination == destination && mountPoint.Name == volumeName)
				}
				if !found {
					return fmt.Errorf("expected the container %s to mount the volume %s at %s, got %v", name, volumeName, destination, inspect.Mounts)
				}
			}
		}

		// the port of the web server is published on the loopback interface only
		web, err := cli.ContainerInspect(ctx, stackWebContainer)
		if err != nil {
			return fmt.Errorf("failed to inspect the container %s: %w", stackWebContainer, err)
		}
		bindings := web.NetworkSettings.Ports["80/tcp"]
		if len(bindings) != 1 || bindings[0].HostPort != stackWebPort || bindings[0].HostIP != "127.0.0.1" {
			return fmt.Errorf("expected the port 80 of the container %s to be published as 127.0.0.1:%s, got %v", stackWebContainer, stackWebPort, web.NetworkSettings.Ports)
		}
		for _, mountPoint := range web.Mounts {
			if mountPoint.Destination == "/usr/share/nginx/html/assets" && mountPoint.RW {
				return fmt.Errorf("expected the container %s to mount the volume %s read-only", stackWebContainer, stackAssetsVolume)
			}
		}

		// the health checks pass
		for name := range expectedContainers {
			err := integrationEventually(func() error {
				inspect, err := cli.ContainerInspect(ctx, name)
				if err != nil {
					return fmt.Errorf("failed to inspect the container %s: %w", name, err)
				}
				if inspect.State.Health == nil || inspect.State.Health.Status != container.Healthy {
					return fmt.Errorf("expected the container %s to be healthy, got %+v", name, inspect.State.Health)
				}
				return nil
			})
			if err != nil {
				return err
			}
		}

		// the settings which are only visible inside of the containers
		expectOutput := func(containerName string, expected string, command ...string) error {
			return integrationEventually(func() error {
				output, err := integrationExec(ctx, cli, containerName, command...)
				if err != nil {
					return err
				}
				if !strings.Contains(output, expected) {
					return fmt.Errorf("expected the output of %q in the container %s to contain '%s', got '%s'", command, containerName, expected, output)
				}
				return nil
			})
		}
		expectFailure := func(containerName string, command ...string) error {
			if output, err := integrationExec(ctx, cli, containerName, command...); err == nil {
				return fmt.Errorf("expected %q in the container %s to fail, got '%s'", command, containerName, output)
			}
			return nil
		}
		wget := func(url string) []string {
			return []string{"wget", "-q", "-T", "5", "-O", "-", url}
		}

		checks := []error{
			// the application answers with its own aliases, the uploaded file is served
			expectOutput(stackAppContainer, "tftest-stack-app "+settings.appVersion, wget("http://app:8080/version")...),
			expectOutput(stackAppContainer, `"database":"db:6379"`, wget("http://api:8080/config.json")...),
			// the web server is reachable by its aliases and proxies to the alias of the application
			expectOutput(stackAppContainer, "tftest-stack-app "+settings.appVersion, wget("http://web/version")...),
			// the uploaded entrypoint wrote the environment to the volume the web server serves
			expectOutput(stackAppContainer, settings.appEnv, wget("http://www/assets/env")...),
			// the database is reachable from the application by its aliases
			expectOutput(stackAppContainer, "+PONG", "sh", "-c", `printf 'PING\r\nQUIT\r\n' | nc -w 5 db 6379`),
			expectOutput(stackAppContainer, "+PONG", "sh", "-c", `printf 'PING\r\nQUIT\r\n' | nc -w 5 redis 6379`),
			expectOutput(stackDBContainer, "PONG", "redis-cli", "-h", "db", "ping"),
			// the web server resolves the application, but not the database in the backend network
			expectOutput(stackWebContainer, "10.95.1.20", "getent", "hosts", "app"),
			expectFailure(stackWebContainer, "getent", "hosts", "db"),
			// the tmpfs mounts
			expectOutput(stackAppContainer, "/scratch tmpfs", "cat", "/proc/mounts"),
			expectOutput(stackDBContainer, "/run/redis tmpfs", "cat", "/proc/mounts"),
			// the volume of the database is used
			expectOutput(stackDBContainer, "appendonly", "ls", "/data"),
		}
		for _, err := range checks {
			if err != nil {
				return err
			}
		}

		// the capabilities of the application: NET_ADMIN (12) is added, MKNOD (27) is dropped
		status, err := integrationExec(ctx, cli, stackAppContainer, "cat", "/proc/1/status")
		if err != nil {
			return err
		}
		boundingSet := regexp.MustCompile(`CapBnd:\s*([0-9a-f]+)`).FindStringSubmatch(status)
		if boundingSet == nil {
			return fmt.Errorf("failed to find the capabilities of the container %s in '%s'", stackAppContainer, status)
		}
		capabilities, err := strconv.ParseUint(boundingSet[1], 16, 64)
		if err != nil {
			return fmt.Errorf("failed to parse the capabilities '%s' of the container %s: %w", boundingSet[1], stackAppContainer, err)
		}
		if capabilities&(1<<12) == 0 || capabilities&(1<<27) != 0 {
			return fmt.Errorf("expected the container %s to have the capability NET_ADMIN, but not MKNOD, got %s", stackAppContainer, boundingSet[1])
		}

		// rootless Podman 4 does not apply the ulimits, the provider warns about it
		if !integrationRootlessPodman(t) || !integrationContainerUpdateReplaces(t) {
			if err := expectOutput(stackAppContainer, "2048", "sh", "-c", "ulimit -n"); err != nil {
				return err
			}
		}

		// the published port is reachable from the host, if the engine runs on the host of the tests
		if strings.HasPrefix(integrationProviderConfig(t).DefaultConfig.Host, "unix://") {
			err := integrationEventually(func() error {
				httpClient := &http.Client{Timeout: 10 * time.Second}
				response, err := httpClient.Get("http://127.0.0.1:" + stackWebPort + "/version")
				if err != nil {
					return fmt.Errorf("failed to reach the published port of the container %s: %w", stackWebContainer, err)
				}
				defer response.Body.Close() //nolint:errcheck

				body, err := io.ReadAll(response.Body)
				if err != nil {
					return fmt.Errorf("failed to read the response of the container %s: %w", stackWebContainer, err)
				}
				if expected := "tftest-stack-app " + settings.appVersion; response.StatusCode != http.StatusOK || !strings.Contains(string(body), expected) {
					return fmt.Errorf("expected the published port of the container %s to answer with '%s', got status %d: %s", stackWebContainer, expected, response.StatusCode, body)
				}
				return nil
			})
			if err != nil {
				return err
			}
		}

		return nil
	}
}
