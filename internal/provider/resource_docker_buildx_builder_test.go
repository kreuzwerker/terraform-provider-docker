package provider

import (
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	pkgerrors "github.com/pkg/errors"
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

// TestAccDockerBuildxBuilder_ChangeDockerContainer changes an attribute of the docker_container
// block. A builder has no update, so the change has to replace it.
func TestAccDockerBuildxBuilder_ChangeDockerContainer(t *testing.T) {
	config := `
resource "docker_buildx_builder" "foo" {
  name = "tftest-buildx-change"
  docker_container {
    image          = "moby/buildkit:v0.22.0"
    restart_policy = "%s"
  }
}
`
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(config, "no"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("docker_buildx_builder.foo", "docker_container.0.restart_policy", "no"),
				),
			},
			{
				Config: fmt.Sprintf(config, "always"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("docker_buildx_builder.foo", "docker_container.0.restart_policy", "always"),
				),
			},
		},
	})
}

// TestAccDockerBuildxBuilder_FailedBootstrap creates a builder which cannot be booted, because
// its BuildKit image does not exist. The builder must not stay behind: a second apply has to
// fail for the same reason instead of finding the name taken, and the destroy has to remove it.
func TestAccDockerBuildxBuilder_FailedBootstrap(t *testing.T) {
	config := `
resource "docker_buildx_builder" "foo" {
  name      = "tftest-buildx-failed-bootstrap"
  bootstrap = true
  docker_container {
    image = "127.0.0.1:1/tftest/no-such-buildkit:latest"
  }
}
`
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		CheckDestroy: func(*terraform.State) error {
			if err := testAccDockerCLI(t, "buildx", "inspect", "tftest-buildx-failed-bootstrap").Run(); err == nil {
				return fmt.Errorf("the builder tftest-buildx-failed-bootstrap still exists")
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`failed to bootstrap Buildx builder`),
			},
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`failed to bootstrap Buildx builder`),
			},
		},
	})
}

// TestBuildxBuilderSchemaForcesNew makes sure that every attribute replaces the builder,
// because the resource has no update function.
func TestBuildxBuilderSchemaForcesNew(t *testing.T) {
	var check func(path string, attributes map[string]*schema.Schema)
	check = func(path string, attributes map[string]*schema.Schema) {
		for name, attribute := range attributes {
			if !attribute.ForceNew && (attribute.Optional || attribute.Required) {
				t.Errorf("attribute %s%s is not ForceNew", path, name)
			}
			if nested, ok := attribute.Elem.(*schema.Resource); ok {
				check(path+name+".", nested.Schema)
			}
		}
	}
	check("", resourceDockerBuildxBuilder().Schema)
}

func TestIsBuilderNotFoundError(t *testing.T) {
	// the error of buildx (store/storeutil) for a builder which does not exist
	notFound := pkgerrors.Errorf("no builder %q found", "foo")

	if !isBuilderNotFoundError(notFound, "foo") {
		t.Fatalf("expected '%s' to be a not found error of builder foo", notFound)
	}
	if isBuilderNotFoundError(notFound, "bar") {
		t.Fatalf("expected '%s' not to be a not found error of builder bar", notFound)
	}
	if isBuilderNotFoundError(fmt.Errorf("failed to lock the store"), "foo") {
		t.Fatal("expected another error not to be a not found error")
	}
	if isBuilderNotFoundError(nil, "foo") {
		t.Fatal("expected no error not to be a not found error")
	}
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
