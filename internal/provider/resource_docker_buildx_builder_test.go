package provider

import (
	"reflect"
	"sort"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
)

func TestAccDockerBuildxBuilder_DockerContainerDriver(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_buildx_builder", "testAccDockerBuildxBuilderDockerContainer"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("docker_buildx_builder.foo", "name"),
				),
			},
		},
	})
}

func TestAccDockerBuildxBuilder_OutOfBandDeletion(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_buildx_builder", "testAccDockerBuildxBuilderDockerContainer"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("docker_buildx_builder.foo", "name"),
				),
			},
			{
				// This step simulates the external deletion or non-existence of the resource
				PreConfig: func() {
					// buildx is a plugin of the Docker CLI, which is needed for Podman as well
					if err := testAccDockerCLI(t, "buildx", "rm", "foo").Run(); err != nil {
						t.Fatalf("failed to delete resource externally: %v", err)
					}
				},
				PlanOnly: true,
				Config:   loadTestConfiguration(t, RESOURCE, "docker_buildx_builder", "testAccDockerBuildxBuilderDockerContainer"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("docker_buildx_builder.foo", "name", "test"),
				),
				// We expect the plan to show that the resource will be recreated because it was deleted out-of-band
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// TestAccDockerBuildxBuilder_GeneratedName creates a builder without a name. The name
// buildx generates is stored in the state and must not be planned as a change afterwards.
func TestAccDockerBuildxBuilder_GeneratedName(t *testing.T) {
	config := `
resource "docker_buildx_builder" "foo" {
  docker_container {
    image = "moby/buildkit:v0.22.0"
  }
}
`
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("docker_buildx_builder.foo", "name"),
					resource.TestCheckResourceAttrPair("docker_buildx_builder.foo", "id", "docker_buildx_builder.foo", "name"),
				),
			},
			{
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
		},
	})
}

func TestProcessDriverOptions(t *testing.T) {
	options := processDriverOptions(map[string]interface{}{
		"image":          "moby/buildkit:v0.22.0",
		"memory_swap":    "2g",
		"cgroup_parent":  "",
		"default_load":   true,
		"restart_policy": "always",
		"env": map[string]interface{}{
			"HTTP_PROXY": "http://proxy:3128",
			"no_proxy":   "localhost",
		},
	})
	sort.Strings(options)

	expected := []string{
		"default-load=true",
		"env.HTTP_PROXY=http://proxy:3128",
		"env.no_proxy=localhost",
		"image=moby/buildkit:v0.22.0",
		"memory-swap=2g",
		"restart-policy=always",
	}
	if !reflect.DeepEqual(options, expected) {
		t.Fatalf("expected driver options %#v, got %#v", expected, options)
	}
}
