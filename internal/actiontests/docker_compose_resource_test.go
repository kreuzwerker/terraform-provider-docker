package actiontests

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	containertypes "github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	dockerclient "github.com/docker/docker/client"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func TestAccDockerCompose_basicUpdate(t *testing.T) {
	preCheckDocker(t)

	projectName := fmt.Sprintf("tfacc-docker-compose-%d", time.Now().UnixNano())
	fixturesDir := composeResourceFixturesDir(t)
	var web containertypes.InspectResponse
	var worker containertypes.InspectResponse

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			preCheckDocker(t)
		},
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		CheckDestroy:             testCheckComposeProjectRemoved(projectName),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadComposeResourceTestConfiguration(t, "testAccDockerComposeConfig"), projectName, fixturesDir),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("docker_compose.test", "project_name", projectName),
					resource.TestCheckResourceAttr("docker_compose.test", "remove_orphans", "true"),
					testCheckComposeContainerRunning(projectName, "web", &web),
					testCheckComposeContainerRunning(projectName, "worker", &worker),
				),
			},
			{
				Config: fmt.Sprintf(loadComposeResourceTestConfiguration(t, "testAccDockerComposeUpdatedConfig"), projectName, fixturesDir),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("docker_compose.test", "project_name", projectName),
					testCheckComposeContainerRunning(projectName, "web", &web),
					testCheckComposeContainerAbsent(projectName, "worker"),
				),
			},
		},
	})
}

// TestAccDockerCompose_projectNameReplacesProject changes the project name: the application of the
// old name must be removed instead of being left behind without an owner.
func TestAccDockerCompose_projectNameReplacesProject(t *testing.T) {
	preCheckDocker(t)

	projectName := fmt.Sprintf("tfacc-docker-compose-name-%d", time.Now().UnixNano())
	renamedProjectName := projectName + "-renamed"
	fixturesDir := composeResourceFixturesDir(t)
	var web containertypes.InspectResponse

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			preCheckDocker(t)
		},
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		CheckDestroy: resource.ComposeTestCheckFunc(
			testCheckComposeProjectRemoved(projectName),
			testCheckComposeProjectRemoved(renamedProjectName),
		),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadComposeResourceTestConfiguration(t, "testAccDockerComposeUpdatedConfig"), projectName, fixturesDir),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("docker_compose.test", "project_name", projectName),
					testCheckComposeContainerRunning(projectName, "web", &web),
				),
			},
			{
				Config: fmt.Sprintf(loadComposeResourceTestConfiguration(t, "testAccDockerComposeUpdatedConfig"), renamedProjectName, fixturesDir),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("docker_compose.test", plancheck.ResourceActionReplace),
					},
					PostApplyPostRefresh: []plancheck.PlanCheck{
						plancheck.ExpectEmptyPlan(),
					},
				},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("docker_compose.test", "id", renamedProjectName),
					resource.TestCheckResourceAttr("docker_compose.test", "project_name", renamedProjectName),
					testCheckComposeContainerRunning(renamedProjectName, "web", &web),
					testCheckComposeProjectRemoved(projectName),
				),
			},
		},
	})
}

// TestAccDockerCompose_removedServiceContainer removes the container of one service outside of
// Terraform: the next plan must show an update and the apply must start the service again.
func TestAccDockerCompose_removedServiceContainer(t *testing.T) {
	preCheckDocker(t)

	projectName := fmt.Sprintf("tfacc-docker-compose-drift-%d", time.Now().UnixNano())
	fixturesDir := composeResourceFixturesDir(t)
	config := fmt.Sprintf(loadComposeResourceTestConfiguration(t, "testAccDockerComposeConfig"), projectName, fixturesDir)
	var web containertypes.InspectResponse
	var worker containertypes.InspectResponse

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			preCheckDocker(t)
		},
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		CheckDestroy:             testCheckComposeProjectRemoved(projectName),
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{
						plancheck.ExpectEmptyPlan(),
					},
				},
				Check: resource.ComposeTestCheckFunc(
					testCheckComposeContainerRunning(projectName, "web", &web),
					testCheckComposeContainerRunning(projectName, "worker", &worker),
				),
			},
			{
				PreConfig: func() {
					client, err := newDockerClient()
					if err != nil {
						t.Fatalf("failed to create the Docker client: %v", err)
					}
					defer client.Close() // nolint:errcheck

					if err := client.ContainerRemove(context.Background(), worker.ID, containertypes.RemoveOptions{Force: true}); err != nil {
						t.Fatalf("failed to remove the container of the service worker: %v", err)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("docker_compose.test", plancheck.ResourceActionUpdate),
					},
					PostApplyPostRefresh: []plancheck.PlanCheck{
						plancheck.ExpectEmptyPlan(),
					},
				},
				Check: resource.ComposeTestCheckFunc(
					testCheckComposeContainerRunning(projectName, "web", &web),
					testCheckComposeContainerRunning(projectName, "worker", &worker),
				),
			},
		},
	})
}

func TestAccDockerCompose_profilesAndEnvFiles(t *testing.T) {
	preCheckDocker(t)

	projectName := fmt.Sprintf("tfacc-docker-compose-profiles-%d", time.Now().UnixNano())
	fixturesDir := composeResourceFixturesDir(t)
	var app containertypes.InspectResponse
	var optional containertypes.InspectResponse

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			preCheckDocker(t)
		},
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		CheckDestroy:             testCheckComposeProjectRemoved(projectName),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadComposeResourceTestConfiguration(t, "testAccDockerComposeProfilesConfig"), projectName, fixturesDir, fixturesDir),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("docker_compose.test", "project_name", projectName),
					resource.TestCheckResourceAttr("docker_compose.test", "profiles.#", "1"),
					resource.TestCheckResourceAttr("docker_compose.test", "env_files.#", "1"),
					testCheckComposeContainerRunning(projectName, "app", &app),
					testCheckComposeContainerRunning(projectName, "optional", &optional),
					testCheckComposeContainerHasEnv(projectName, "app", "COMPOSE_MESSAGE=from-env-file"),
				),
			},
		},
	})
}

// TestAccDockerCompose_destroyRemovesDisabledProfile disables a profile after its service was
// started. As with the Compose CLI the container of the service keeps running, but the destroy
// must remove it together with the rest of the application.
func TestAccDockerCompose_destroyRemovesDisabledProfile(t *testing.T) {
	preCheckDocker(t)

	projectName := fmt.Sprintf("tfacc-docker-compose-disabled-profile-%d", time.Now().UnixNano())
	fixturesDir := composeResourceFixturesDir(t)
	var app containertypes.InspectResponse
	var optional containertypes.InspectResponse

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			preCheckDocker(t)
		},
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		CheckDestroy:             testCheckComposeProjectRemoved(projectName),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadComposeResourceTestConfiguration(t, "testAccDockerComposeProfilesConfig"), projectName, fixturesDir, fixturesDir),
				Check: resource.ComposeTestCheckFunc(
					testCheckComposeContainerRunning(projectName, "app", &app),
					testCheckComposeContainerRunning(projectName, "optional", &optional),
				),
			},
			{
				Config: fmt.Sprintf(loadComposeResourceTestConfiguration(t, "testAccDockerComposeProfilesDisabledConfig"), projectName, fixturesDir, fixturesDir),
				Check: resource.ComposeTestCheckFunc(
					testCheckComposeContainerRunning(projectName, "app", &app),
					testCheckComposeContainerRunning(projectName, "optional", &optional),
				),
			},
		},
	})
}

// TestAccDockerCompose_failedStartIsCleanedUp applies an application with a service which cannot
// be started. The containers which exist by then must not be left behind: the application is
// stored as tainted and removed by the destroy.
func TestAccDockerCompose_failedStartIsCleanedUp(t *testing.T) {
	preCheckDocker(t)

	projectName := fmt.Sprintf("tfacc-docker-compose-start-fails-%d", time.Now().UnixNano())
	fixturesDir := composeResourceFixturesDir(t)

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			preCheckDocker(t)
		},
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		CheckDestroy:             testCheckComposeProjectRemoved(projectName),
		Steps: []resource.TestStep{
			{
				Config:      fmt.Sprintf(loadComposeResourceTestConfiguration(t, "testAccDockerComposeStartFailsConfig"), projectName, fixturesDir),
				ExpectError: regexp.MustCompile(`Docker Compose start failed`),
			},
		},
	})
}

// TestAccDockerCompose_waitTimeoutExpires waits for a service which never becomes healthy: the
// apply must fail when the timeout expires instead of reporting success.
func TestAccDockerCompose_waitTimeoutExpires(t *testing.T) {
	preCheckDocker(t)

	projectName := fmt.Sprintf("tfacc-docker-compose-wait-timeout-%d", time.Now().UnixNano())
	fixturesDir := composeResourceFixturesDir(t)

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			preCheckDocker(t)
		},
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		CheckDestroy:             testCheckComposeProjectRemoved(projectName),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadComposeResourceTestConfiguration(t, "testAccDockerComposeWaitTimeoutConfig"), projectName, fixturesDir),
				// Compose reports the expired timeout itself if it is busy with the engine at that moment
				ExpectError: regexp.MustCompile(`application\s+not\s+healthy\s+after\s+5s`),
			},
		},
	})
}

// TestAccDockerCompose_destroyWithoutComposeFile deletes the Compose file before the destroy: the
// application must still be removed, by its project name.
func TestAccDockerCompose_destroyWithoutComposeFile(t *testing.T) {
	preCheckDocker(t)

	projectName := fmt.Sprintf("tfacc-docker-compose-no-file-%d", time.Now().UnixNano())
	fixturesDir := copyComposeResourceFixtures(t)
	config := fmt.Sprintf(loadComposeResourceTestConfiguration(t, "testAccDockerComposeConfig"), projectName, fixturesDir)
	var web containertypes.InspectResponse
	var worker containertypes.InspectResponse

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			preCheckDocker(t)
		},
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		CheckDestroy:             testCheckComposeProjectRemoved(projectName),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					testCheckComposeContainerRunning(projectName, "web", &web),
					testCheckComposeContainerRunning(projectName, "worker", &worker),
				),
			},
			{
				PreConfig: func() {
					if err := os.Remove(filepath.Join(fixturesDir, "testAccDockerComposeConfig.compose.yaml")); err != nil {
						t.Fatalf("failed to remove the compose fixture: %v", err)
					}
				},
				// the resource leaves the configuration together with its file
				Config: `resource "terraform_data" "placeholder" {}`,
				Check:  testCheckComposeProjectRemoved(projectName),
			},
		},
	})
}

func TestAccDockerCompose_inPlaceComposeYAMLUpdate(t *testing.T) {
	preCheckDocker(t)

	projectName := fmt.Sprintf("tfacc-docker-compose-yaml-drift-%d", time.Now().UnixNano())
	fixturesDir := copyComposeResourceFixtures(t)
	config := fmt.Sprintf(loadComposeResourceTestConfiguration(t, "testAccDockerComposeConfig"), projectName, fixturesDir)
	var web containertypes.InspectResponse
	var worker containertypes.InspectResponse

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			preCheckDocker(t)
		},
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		CheckDestroy:             testCheckComposeProjectRemoved(projectName),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("docker_compose.test", "project_name", projectName),
					testCheckComposeContainerRunning(projectName, "web", &web),
					testCheckComposeContainerRunning(projectName, "worker", &worker),
				),
			},
			{
				PreConfig: func() {
					updatedYAML, err := os.ReadFile(filepath.Join(composeResourceFixturesDir(t), "testAccDockerComposeUpdatedConfig.compose.yaml"))
					if err != nil {
						t.Fatalf("failed to read updated compose fixture: %v", err)
					}
					writeComposeFixtureFile(t, fixturesDir, "testAccDockerComposeConfig.compose.yaml", string(updatedYAML))
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("docker_compose.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("docker_compose.test", "project_name", projectName),
					testCheckComposeContainerRunning(projectName, "web", &web),
					testCheckComposeContainerAbsent(projectName, "worker"),
				),
			},
		},
	})
}

func TestAccDockerCompose_inPlaceEnvFileUpdate(t *testing.T) {
	preCheckDocker(t)

	projectName := fmt.Sprintf("tfacc-docker-compose-env-drift-%d", time.Now().UnixNano())
	fixturesDir := copyComposeResourceFixtures(t)
	config := fmt.Sprintf(loadComposeResourceTestConfiguration(t, "testAccDockerComposeProfilesConfig"), projectName, fixturesDir, fixturesDir)
	var app containertypes.InspectResponse
	var optional containertypes.InspectResponse

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			preCheckDocker(t)
		},
		ProtoV6ProviderFactories: protoV6ProviderFactories(),
		CheckDestroy:             testCheckComposeProjectRemoved(projectName),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("docker_compose.test", "project_name", projectName),
					testCheckComposeContainerRunning(projectName, "app", &app),
					testCheckComposeContainerRunning(projectName, "optional", &optional),
					testCheckComposeContainerHasEnv(projectName, "app", "COMPOSE_MESSAGE=from-env-file"),
				),
			},
			{
				PreConfig: func() {
					writeComposeFixtureFile(t, fixturesDir, "testAccDockerCompose.env", "COMPOSE_MESSAGE=from-env-file-updated\n")
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("docker_compose.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("docker_compose.test", "project_name", projectName),
					testCheckComposeContainerRunning(projectName, "app", &app),
					testCheckComposeContainerRunning(projectName, "optional", &optional),
					testCheckComposeContainerHasEnv(projectName, "app", "COMPOSE_MESSAGE=from-env-file-updated"),
				),
			},
		},
	})
}

func loadComposeResourceTestConfiguration(t *testing.T, testName string) string {
	t.Helper()

	workingDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to get current working directory: %v", err)
	}

	configurationPath := filepath.Join(workingDir, "..", "..", "testdata", "resources", "docker_compose", testName+".tf")
	configurationContent, err := os.ReadFile(configurationPath)
	if err != nil {
		t.Fatalf("failed to read test configuration at %q: %v", configurationPath, err)
	}

	return string(configurationContent)
}

func composeResourceFixturesDir(t *testing.T) string {
	t.Helper()

	workingDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to get current working directory: %v", err)
	}

	// the directory is written into the configurations, where a backslash starts an escape sequence
	return filepath.ToSlash(filepath.Join(workingDir, "..", "..", "testdata", "resources", "docker_compose"))
}

func copyComposeResourceFixtures(t *testing.T) string {
	t.Helper()

	sourceDir := composeResourceFixturesDir(t)
	destDir := filepath.ToSlash(t.TempDir())

	entries, err := os.ReadDir(sourceDir)
	if err != nil {
		t.Fatalf("failed to read compose fixtures at %q: %v", sourceDir, err)
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		sourcePath := filepath.Join(sourceDir, entry.Name())
		content, err := os.ReadFile(sourcePath)
		if err != nil {
			t.Fatalf("failed to read compose fixture %q: %v", sourcePath, err)
		}

		destPath := filepath.Join(destDir, entry.Name())
		if err := os.WriteFile(destPath, content, 0o644); err != nil {
			t.Fatalf("failed to write temp compose fixture %q: %v", destPath, err)
		}
	}

	return destDir
}

func writeComposeFixtureFile(t *testing.T, fixturesDir string, fileName string, content string) {
	t.Helper()

	path := filepath.Join(fixturesDir, fileName)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("failed to write compose fixture %q: %v", path, err)
	}
}

func testCheckComposeContainerRunning(projectName string, serviceName string, runningContainer *containertypes.InspectResponse) resource.TestCheckFunc {
	return func(*terraform.State) error {
		inspected, err := inspectComposeContainer(projectName, serviceName)
		if err != nil {
			return err
		}

		if !inspected.State.Running {
			return fmt.Errorf("compose container %q for project %q is not running", serviceName, projectName)
		}

		*runningContainer = inspected
		return nil
	}
}

func testCheckComposeContainerAbsent(projectName string, serviceName string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		client, err := newDockerClient()
		if err != nil {
			return err
		}
		defer client.Close() // nolint:errcheck

		containers, err := client.ContainerList(context.Background(), containertypes.ListOptions{
			All:     true,
			Filters: composeContainerFilters(projectName, serviceName),
		})
		if err != nil {
			return err
		}

		if len(containers) != 0 {
			return fmt.Errorf("expected compose service %q for project %q to be removed, found %d container(s)", serviceName, projectName, len(containers))
		}

		return nil
	}
}

func testCheckComposeContainerHasEnv(projectName string, serviceName string, wantedEnv string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		inspected, err := inspectComposeContainer(projectName, serviceName)
		if err != nil {
			return err
		}

		for _, env := range inspected.Config.Env {
			if env == wantedEnv {
				return nil
			}
		}

		return fmt.Errorf("compose container %q for project %q does not contain env %q: %#v", serviceName, projectName, wantedEnv, inspected.Config.Env)
	}
}

func testCheckComposeProjectRemoved(projectName string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		client, err := newDockerClient()
		if err != nil {
			return err
		}
		defer client.Close() // nolint:errcheck

		containers, err := client.ContainerList(context.Background(), containertypes.ListOptions{
			All: true,
			Filters: filters.NewArgs(
				filters.Arg("label", "com.docker.compose.project="+projectName),
			),
		})
		if err != nil {
			return err
		}

		if len(containers) != 0 {
			serviceNames := make([]string, 0, len(containers))
			for _, container := range containers {
				serviceNames = append(serviceNames, container.Labels["com.docker.compose.service"])
			}
			return fmt.Errorf("compose project %q still has containers: %s", projectName, strings.Join(serviceNames, ", "))
		}

		return nil
	}
}

func inspectComposeContainer(projectName string, serviceName string) (containertypes.InspectResponse, error) {
	client, err := newDockerClient()
	if err != nil {
		return containertypes.InspectResponse{}, err
	}
	defer client.Close() // nolint:errcheck

	containers, err := client.ContainerList(context.Background(), containertypes.ListOptions{
		All:     true,
		Filters: composeContainerFilters(projectName, serviceName),
	})
	if err != nil {
		return containertypes.InspectResponse{}, err
	}

	if len(containers) == 0 {
		return containertypes.InspectResponse{}, fmt.Errorf("compose service %q for project %q not found", serviceName, projectName)
	}

	inspected, err := client.ContainerInspect(context.Background(), containers[0].ID)
	if err != nil {
		return containertypes.InspectResponse{}, fmt.Errorf("container could not be inspected: %s", err)
	}

	return inspected, nil
}

func composeContainerFilters(projectName string, serviceName string) filters.Args {
	return filters.NewArgs(
		filters.Arg("label", "com.docker.compose.project="+projectName),
		filters.Arg("label", "com.docker.compose.service="+serviceName),
	)
}

func newDockerClient() (*dockerclient.Client, error) {
	return dockerclient.NewClientWithOpts(dockerclient.FromEnv, dockerclient.WithAPIVersionNegotiation())
}
