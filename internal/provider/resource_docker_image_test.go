package provider

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	dockerBuildTypes "github.com/docker/docker/api/types/build"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/registry"
	"github.com/docker/go-units"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

var contentDigestRegexp = regexp.MustCompile(`\A[A-Za-z0-9_\+\.-]+:[A-Fa-f0-9]+\z`)

func TestAccDockerRegistryImageResource_mapping(t *testing.T) {
	assert := func(condition bool, msg string) {
		if !condition {
			t.Errorf("assertion failed: wrong build parameter %s", msg)
		}
	}

	dummyProvider := New("dev")()
	dummyResource := dummyProvider.ResourcesMap["docker_image"]
	dummyResource.CreateContext = func(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {

		if value, ok := d.GetOk("build"); ok {
			for _, rawBuild := range value.(*schema.Set).List() {
				build := rawBuild.(map[string]interface{})
				// build := d.Get("build").([]interface{})[0].(map[string]interface{})
				options := createImageBuildOptions(build)

				assert(options.SuppressOutput == true, "SuppressOutput")
				assert(options.RemoteContext == "fooRemoteContext", "RemoteContext")
				assert(options.NoCache == true, "NoCache")
				assert(options.Remove == true, "Remove")
				assert(options.ForceRemove == true, "ForceRemove")
				assert(options.PullParent == true, "PullParent")
				assert(options.Isolation == container.Isolation("hyperv"), "Isolation")
				assert(options.CPUSetCPUs == "fooCpuSetCpus", "CPUSetCPUs")
				assert(options.CPUSetMems == "fooCpuSetMems", "CPUSetMems")
				assert(options.CPUShares == int64(4), "CPUShares")
				assert(options.CPUQuota == int64(5), "CPUQuota")
				assert(options.CPUPeriod == int64(6), "CPUPeriod")
				assert(options.Memory == int64(1), "Memory")
				assert(options.MemorySwap == int64(2), "MemorySwap")
				assert(options.CgroupParent == "fooCgroupParent", "CgroupParent")
				assert(options.NetworkMode == "fooNetworkMode", "NetworkMode")
				assert(options.ShmSize == int64(3), "ShmSize")
				assert(options.Dockerfile == "fooDockerfile", "Dockerfile")
				assert(len(options.Ulimits) == 1, "Ulimits")
				assert(reflect.DeepEqual(*options.Ulimits[0], units.Ulimit{
					Name: "foo",
					Hard: int64(1),
					Soft: int64(2),
				}), "Ulimits")
				assert(len(options.BuildArgs) == 1, "BuildArgs")
				// DevSkim: ignore DS137138
				assert(*options.BuildArgs["HTTP_PROXY"] == "http://10.20.30.2:1234", "BuildArgs")
				assert(len(options.AuthConfigs) == 1, "AuthConfigs")
				assert(reflect.DeepEqual(options.AuthConfigs["foo.host"], registry.AuthConfig{
					Username:      "fooUserName",
					Password:      "fooPassword",
					Auth:          "fooAuth",
					Email:         "fooEmail",
					ServerAddress: "fooServerAddress",
					IdentityToken: "fooIdentityToken",
					RegistryToken: "fooRegistryToken",
				}), "AuthConfigs")
				assert(reflect.DeepEqual(options.Labels, map[string]string{"foo": "bar"}), "Labels")
				assert(options.Squash == true, "Squash")
				assert(reflect.DeepEqual(options.CacheFrom, []string{"fooCacheFrom", "barCacheFrom"}), "CacheFrom")
				assert(reflect.DeepEqual(options.SecurityOpt, []string{"fooSecurityOpt", "barSecurityOpt"}), "SecurityOpt")
				assert(reflect.DeepEqual(options.ExtraHosts, []string{"fooExtraHost", "barExtraHost"}), "ExtraHosts")
				assert(options.Target == "fooTarget", "Target")
				assert(options.SessionID == "fooSessionId", "SessionID")
				assert(options.Platform == "fooPlatform", "Platform")
				assert(options.Version == dockerBuildTypes.BuilderVersion("1"), "Version")
				assert(options.BuildID == "fooBuildId", "BuildID")
				// output
				d.SetId("foo")
			}
		}
		return nil
	}
	dummyResource.UpdateContext = func(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
		return nil
	}
	dummyResource.DeleteContext = func(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
		return nil
	}
	dummyResource.ReadContext = func(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
		d.Set("id", "foo")
		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck: func() { testAccPreCheck(t) },
		ProviderFactories: map[string]func() (*schema.Provider, error){
			"docker": func() (*schema.Provider, error) {
				return dummyProvider, nil
			},
		},
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_image", "testBuildDockerImageMappingConfig"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("docker_image.foo", "id"),
				),
			},
		},
	})
}

func TestAccDockerImage_basic(t *testing.T) {
	// run a Docker container which refers the Docker image to test "force_remove" option
	containerName := "test-docker-image-force-remove"
	ctx := context.Background()
	if err := testAccContainerCLI(t, "run", "--rm", "-d", "--name", containerName, "alpine:3.16.0", "tail", "-f", "/dev/null").Run(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		// removing the image forcibly must neither stop nor remove the container which uses it
		output, err := testAccContainerCLI(t, "inspect", "--format", "{{.State.Running}}", containerName).Output()
		if err != nil {
			t.Errorf("the Docker container %s does not exist anymore after its image was removed: %v", containerName, err)
			return
		}
		if strings.TrimSpace(string(output)) != "true" {
			t.Errorf("the Docker container %s is not running anymore after its image was removed", containerName)
		}
		if err := testAccContainerCLI(t, "stop", containerName).Run(); err != nil {
			t.Logf("failed to stop the Docker container %s: %v", containerName, err)
		}
	}()
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		CheckDestroy: func(state *terraform.State) error {
			return testAccDockerImageDestroy(ctx, state)
		},
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_image", "testAccDockerImageConfig"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestMatchResourceAttr("docker_image.foo", "repo_digest", imageRepoDigestRegexp),
				),
			},
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_image", "testAccForceRemoveDockerImage"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestMatchResourceAttr("docker_image.test", "repo_digest", imageRepoDigestRegexp),
				),
			},
		},
	})
}

// TestAccDockerImage_noDrift proves that images which are referred to by a short name, by a
// fully qualified name and which are built locally do not show a diff after they were applied,
// no matter how the engine spells their names, and that the triggers replace them.
func TestAccDockerImage_noDrift(t *testing.T) {
	ctx := context.Background()
	wd, _ := os.Getwd()
	buildContext := strings.ReplaceAll(filepath.Join(wd, "..", "..", "scripts", "testing", "docker_registry_image_context"), "\\", "\\\\")
	config := func(trigger string) string {
		return fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_image", "testAccDockerImageNoDrift"), trigger, buildContext, trigger)
	}

	var shortImageID, builtImageID string
	rememberImageIDs := func(s *terraform.State) error {
		shortImageID = s.RootModule().Resources["docker_image.short"].Primary.Attributes["image_id"]
		builtImageID = s.RootModule().Resources["docker_image.built"].Primary.Attributes["image_id"]
		return nil
	}
	checks := resource.ComposeTestCheckFunc(
		// the digest of the manifest list in the spelling of the configured name, on every engine
		resource.TestCheckResourceAttr("docker_image.short", "repo_digest", "busybox@sha256:e8e5cca392e3cf056fcdb3093e7ac2bf83fcf28b3bcf5818fe8ae71cf360c231"),
		resource.TestCheckResourceAttr("data.docker_image.short", "repo_digest", "busybox@sha256:e8e5cca392e3cf056fcdb3093e7ac2bf83fcf28b3bcf5818fe8ae71cf360c231"),
		resource.TestMatchResourceAttr("docker_image.short", "image_id", regexp.MustCompile(`^sha256:[A-Fa-f0-9]+$`)),
		resource.TestCheckResourceAttrPair("data.docker_image.short", "id", "docker_image.short", "image_id"),
		resource.TestMatchResourceAttr("docker_image.qualified", "repo_digest", regexp.MustCompile(`^(docker\.io/library/)?alpine@sha256:[A-Fa-f0-9]+$`)),
		resource.TestMatchResourceAttr("docker_image.built", "image_id", regexp.MustCompile(`^sha256:[A-Fa-f0-9]+$`)),
		resource.TestCheckResourceAttrPair("data.docker_image.built", "id", "docker_image.built", "image_id"),
	)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		CheckDestroy: func(state *terraform.State) error {
			return testAccDockerImageDestroy(ctx, state)
		},
		Steps: []resource.TestStep{
			{
				Config: config("1"),
				Check:  resource.ComposeTestCheckFunc(checks, rememberImageIDs),
			},
			{
				Config:             config("1"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
			{
				// changing the triggers pulls and builds the images again
				Config: config("2"),
				Check: resource.ComposeTestCheckFunc(
					checks,
					func(s *terraform.State) error {
						if imageID := s.RootModule().Resources["docker_image.short"].Primary.Attributes["image_id"]; imageID != shortImageID {
							return fmt.Errorf("expected the pulled image to keep the ID %s, got %s", shortImageID, imageID)
						}
						if imageID := s.RootModule().Resources["docker_image.built"].Primary.Attributes["image_id"]; imageID == "" || builtImageID == "" {
							return fmt.Errorf("expected the built image to have an ID, got '%s' after '%s'", imageID, builtImageID)
						}
						return nil
					},
				),
			},
			{
				Config:             config("2"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
		},
	})
}

// TestAccDockerImage_legacyBuilderSecretsOnPodman proves that the user gets a clear error instead
// of an image without the secrets: the build endpoint of Podman has no BuildKit session.
func TestAccDockerImage_legacyBuilderSecretsOnPodman(t *testing.T) {
	wd, _ := os.Getwd()
	buildContext := strings.ReplaceAll(filepath.Join(wd, "..", "..", "scripts", "testing", "docker_registry_image_context"), "\\", "\\\\")

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			skipIfNotPodman(t)
		},
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config:      fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_image", "testAccDockerImageLegacyBuilderSecrets"), buildContext),
				ExpectError: regexp.MustCompile(`build secrets are not supported by the legacy builder on Podman`),
			},
		},
	})
}

// TestAccDockerImage_legacyBuilderUnsupportedOptionsOnPodman proves that the user gets a clear error
// for the build options the build endpoint of Podman cannot read from the Docker client or ignores,
// instead of the "failed to parse query parameter" answer of the engine or an image which was
// built in another way than configured.
func TestAccDockerImage_legacyBuilderUnsupportedOptionsOnPodman(t *testing.T) {
	wd, _ := os.Getwd()
	buildContext := strings.ReplaceAll(filepath.Join(wd, "..", "..", "scripts", "testing", "docker_registry_image_context"), "\\", "\\\\")

	steps := []resource.TestStep{}
	for _, option := range []struct {
		attribute string
		config    string
	}{
		{"ulimit", "ulimit {\n      name = \"nofile\"\n      soft = 1024\n      hard = 2048\n    }"},
		{"extra_hosts", `extra_hosts = ["registry.local:10.0.0.1"]`},
		{"security_opt", `security_opt = ["seccomp=unconfined"]`},
		{"remote_context", `remote_context = "https://github.com/kreuzwerker/terraform-provider-docker.git"`},
		{`network_mode = "none"`, `network_mode = "none"`},
	} {
		steps = append(steps, resource.TestStep{
			Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_image", "testAccDockerImageLegacyBuilderUnsupported"), buildContext, option.config),
			// Terraform may wrap the message
			ExpectError: regexp.MustCompile(strings.ReplaceAll(regexp.QuoteMeta(fmt.Sprintf("'%s' is not supported by the legacy builder on Podman", option.attribute)), " ", `\s+`)),
		})
	}

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			skipIfNotPodman(t)
		},
		ProviderFactories: providerFactories,
		Steps:             steps,
	})
}

func TestDecodeBuildMessages_keepsOutputOfFailedBuild(t *testing.T) {
	body := `{"stream":"STEP 1/2: FROM busybox\n"}
{"stream":"STEP 2/2: RUN exit 3\n"}
{"stream":"error running container: the requested cgroup controller is not available\n"}
{"errorDetail":{"message":"building at STEP \"RUN exit 3\": exit status 3"},"error":"building at STEP \"RUN exit 3\": exit status 3"}
`
	output, err := decodeBuildMessages(dockerBuildTypes.ImageBuildResponse{Body: io.NopCloser(strings.NewReader(body))})
	if err == nil || !strings.Contains(err.Error(), `building at STEP "RUN exit 3": exit status 3`) {
		t.Fatalf("expected the error of the build, got: %v", err)
	}
	for _, line := range []string{"STEP 2/2: RUN exit 3", "the requested cgroup controller is not available"} {
		if !strings.Contains(output, line) {
			t.Fatalf("expected the build output to contain '%s', got: %s", line, output)
		}
	}
}

func TestDecodeBuildMessages_successfulBuild(t *testing.T) {
	body := `{"stream":"STEP 1/1: FROM busybox\n"}
{"stream":"Successfully built 0123456789ab\n"}
`
	output, err := decodeBuildMessages(dockerBuildTypes.ImageBuildResponse{Body: io.NopCloser(strings.NewReader(body))})
	if err != nil {
		t.Fatalf("expected no error, got: %s", err)
	}
	if !strings.Contains(output, "Successfully built 0123456789ab") {
		t.Fatalf("expected the build output, got: %s", output)
	}
}

func TestAccDockerImage_private(t *testing.T) {
	ctx := context.Background()
	var i image.InspectResponse

	testCheckImageInspect := func(*terraform.State) error {
		if len(i.RepoTags) != 1 ||
			i.RepoTags[0] != "gcr.io:443/google_containers/pause:1.0" {
			return fmt.Errorf("Image RepoTags is wrong: %v", i.RepoTags)
		}

		if len(i.RepoDigests) != 1 ||
			i.RepoDigests[0] != "gcr.io:443/google_containers/pause@sha256:a78c2d6208eff9b672de43f880093100050983047b7b0afe0217d3656e1b0d5f" {
			return fmt.Errorf("Image RepoDigests is wrong: %v", i.RepoDigests)
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		CheckDestroy: func(state *terraform.State) error {
			return testAccDockerImageDestroy(ctx, state)
		},
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_image", "testAddDockerPrivateImageConfig"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestMatchResourceAttr("docker_image.foobar", "repo_digest", imageRepoDigestRegexp),
					testAccImageCreated("docker_image.foobar", &i),
					testCheckImageInspect,
				),
			},
		},
	})
}

func TestAccDockerImage_destroy(t *testing.T) {
	ctx := context.Background()
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		CheckDestroy: func(s *terraform.State) error {
			for _, rs := range s.RootModule().Resources {
				if rs.Type != "docker_image" {
					continue
				}

				client, err := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
				if err != nil {
					return fmt.Errorf("failed to create Docker client: %w", err)
				}
				_, err = client.ImageInspect(ctx, rs.Primary.Attributes["name"])
				if err != nil {
					return err
				}
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_image", "testAccDockerImageKeepLocallyConfig"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestMatchResourceAttr("docker_image.foobarzoo", "repo_digest", imageRepoDigestRegexp),
				),
			},
		},
	})
}

func TestAccDockerImage_data(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                  func() { testAccPreCheck(t) },
		ProviderFactories:         providerFactories,
		PreventPostDestroyRefresh: true,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_image", "testAccDockerImageFromDataConfig"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestMatchResourceAttr("docker_image.foobarbaz", "repo_digest", imageRepoDigestRegexp),
				),
			},
		},
	})
}

func TestAccDockerImage_data_pull_trigger(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                  func() { testAccPreCheck(t) },
		ProviderFactories:         providerFactories,
		PreventPostDestroyRefresh: true,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_image", "testAccDockerImageFromDataConfigWithPullTrigger"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestMatchResourceAttr("docker_image.foobarbazoo", "repo_digest", imageRepoDigestRegexp),
				),
			},
		},
	})
}

func TestAccDockerImage_data_private(t *testing.T) {
	registry := "127.0.0.1:15000"
	image := "127.0.0.1:15000/tftest-service:v1"
	ctx := context.Background()

	resource.Test(t, resource.TestCase{
		PreCheck:                  func() { testAccPreCheck(t) },
		ProviderFactories:         providerFactories,
		PreventPostDestroyRefresh: true,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_image", "testAccDockerImageFromDataPrivateConfig"), registry, image),
				Check: resource.ComposeTestCheckFunc(
					resource.TestMatchResourceAttr("docker_image.foo_private", "repo_digest", imageRepoDigestRegexp),
				),
			},
		},
		CheckDestroy: func(state *terraform.State) error {
			return checkAndRemoveImages(ctx, state)
		},
	})
}

func TestAccDockerImage_data_private_config_file(t *testing.T) {
	registry := "127.0.0.1:15000"
	image := "127.0.0.1:15000/tftest-service:v1"
	wd, _ := os.Getwd()
	dockerConfig := strings.ReplaceAll(filepath.Join(wd, "..", "..", "scripts", "testing", "dockerconfig.json"), "\\", "\\\\")
	ctx := context.Background()

	resource.Test(t, resource.TestCase{
		PreCheck:                  func() { testAccPreCheck(t) },
		ProviderFactories:         providerFactories,
		PreventPostDestroyRefresh: true,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_image", "testAccDockerImageFromDataPrivateConfigFile"), registry, dockerConfig, image),
				Check: resource.ComposeTestCheckFunc(
					resource.TestMatchResourceAttr("docker_image.foo_private", "repo_digest", imageRepoDigestRegexp),
				),
			},
		},
		CheckDestroy: func(state *terraform.State) error {
			return checkAndRemoveImages(ctx, state)
		},
	})
}

func TestAccDockerImage_data_private_config_file_content(t *testing.T) {
	registry := "127.0.0.1:15000"
	image := "127.0.0.1:15000/tftest-service:v1"
	wd, _ := os.Getwd()
	dockerConfig := strings.ReplaceAll(filepath.Join(wd, "..", "..", "scripts", "testing", "dockerconfig.json"), "\\", "\\\\")
	ctx := context.Background()

	resource.Test(t, resource.TestCase{
		PreCheck:                  func() { testAccPreCheck(t) },
		ProviderFactories:         providerFactories,
		PreventPostDestroyRefresh: true,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_image", "testAccDockerImageFromDataPrivateConfigFileContent"), registry, dockerConfig, image),
				Check: resource.ComposeTestCheckFunc(
					resource.TestMatchResourceAttr("docker_image.foo_private", "repo_digest", imageRepoDigestRegexp),
				),
			},
		},
		CheckDestroy: func(state *terraform.State) error {
			return checkAndRemoveImages(ctx, state)
		},
	})
}

// Changing the name attribute should also force a change of the dependent docker container
// This test fails, if we remove the ForceTrue: true from the name attribute
func TestAccDockerImage_name_attr_change(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                  func() { testAccPreCheck(t) },
		ProviderFactories:         providerFactories,
		PreventPostDestroyRefresh: true,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_image", "testAccDockerImageName"), "ubuntu:precise@sha256:18305429afa14ea462f810146ba44d4363ae76e4c8dfc38288cf73aa07485005"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestMatchResourceAttr("docker_image.ubuntu", "repo_digest", imageRepoDigestRegexp),
				),
			},
			{
				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_image", "testAccDockerImageName"), "ubuntu:jammy@sha256:b6b83d3c331794420340093eb706a6f152d9c1fa51b262d9bf34594887c2c7ac"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestMatchResourceAttr("docker_image.ubuntu", "repo_digest", imageRepoDigestRegexp),
				),
			},
		},
	})
}

func TestAccDockerImage_sha265(t *testing.T) {
	ctx := context.Background()
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		CheckDestroy: func(state *terraform.State) error {
			return testAccDockerImageDestroy(ctx, state)
		},
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_image", "testAddDockerImageWithSHA256RepoDigest"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestMatchResourceAttr("docker_image.foobar", "repo_digest", imageRepoDigestRegexp),
				),
			},
		},
	})
}

func testAccDockerImageDestroy(ctx context.Context, s *terraform.State) error {
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "docker_image" {
			continue
		}

		client, err := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
		if err != nil {
			return fmt.Errorf("failed to create Docker client: %w", err)
		}

		_, err = client.ImageInspect(ctx, rs.Primary.Attributes["name"])
		if err == nil {
			return fmt.Errorf("Image still exists")
		}
	}
	return nil
}

func TestAccDockerImage_tag_sha265(t *testing.T) {
	ctx := context.Background()
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		CheckDestroy: func(state *terraform.State) error {
			return testAccDockerImageDestroy(ctx, state)
		},
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_image", "testAccDockerImageWithTagAndSHA256RepoDigest"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestMatchResourceAttr("docker_image.nginx", "repo_digest", imageRepoDigestRegexp),
				),
			},
		},
	})
}

func TestAccDockerImage_platform(t *testing.T) {
	ctx := context.Background()
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		CheckDestroy: func(state *terraform.State) error {
			return testAccDockerImageDestroy(ctx, state)
		},
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_image", "testAccDockerImagePlatform"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("docker_image.foo", "image_id", "sha256:8336f9f1d0946781f428a155536995f0d8a31209d65997e2a379a23e7a441b78"),
				),
			},
		},
	})
}

func TestAccDockerImage_build(t *testing.T) {
	ctx := context.Background()
	wd, _ := os.Getwd()
	dfPath := filepath.Join(wd, "Dockerfile")
	if err := os.WriteFile(dfPath, []byte(testDockerFileExample), 0o644); err != nil {
		t.Fatalf("failed to create a Dockerfile %s for test: %+v", dfPath, err)
	}
	defer os.Remove(dfPath) //nolint:errcheck
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		CheckDestroy: func(state *terraform.State) error {
			return testAccDockerImageDestroy(ctx, state)
		},
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_image", "testCreateDockerImage"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestMatchResourceAttr("docker_image.test", "name", contentDigestRegexp),
				),
			},
		},
	})
}

func TestAccDockerImage_buildx_buildlog(t *testing.T) {
	ctx := context.Background()
	wd, _ := os.Getwd()
	dfPath := filepath.Join(wd, "Dockerfile")
	buildLogPath := filepath.Join(wd, "build.log")
	if err := os.WriteFile(dfPath, []byte(testDockerFileExample), 0o644); err != nil {
		t.Fatalf("failed to create a Dockerfile %s for test: %+v", dfPath, err)
	}
	defer os.Remove(dfPath) //nolint:errcheck

	testCheckBuildLog := func(*terraform.State) error {
		// list all contents of the wd variable
		_, err := os.Stat(buildLogPath)
		if err != nil {
			return fmt.Errorf("Expected file does not exist at path %s, %w", buildLogPath, err)
		}
		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		CheckDestroy: func(state *terraform.State) error {
			return testAccDockerImageDestroy(ctx, state)
		},
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_image", "testDockerImageBuildxBuildLog"), strings.ReplaceAll(buildLogPath, "\\", "\\\\")),
				Check: resource.ComposeTestCheckFunc(
					resource.TestMatchResourceAttr("docker_image.test", "name", contentDigestRegexp),
					testCheckBuildLog,
				),
			},
		},
	})
}

func TestAccDockerImageSecrets_build(t *testing.T) {
	const testDockerFileWithSecret = `
	FROM python:3-bookworm

	WORKDIR /app

	ARG test_arg

	RUN echo ${test_arg} > test_arg.txt

	RUN --mount=type=secret,id=TEST_SECRET_SRC \
        --mount=type=secret,id=TEST_SECRET_ENV \
		apt-get update -qq`

	ctx := context.Background()
	wd, _ := os.Getwd()
	dfPath := filepath.Join(wd, "Dockerfile")
	if err := os.WriteFile(dfPath, []byte(testDockerFileWithSecret), 0o644); err != nil {
		t.Fatalf("failed to create a Dockerfile %s for test: %+v", dfPath, err)
	}
	defer os.Remove(dfPath) //nolint:errcheck

	const secretContent = "THIS IS A SECRET"
	sPath := filepath.Join(wd, "secret")
	if err := os.WriteFile(sPath, []byte(secretContent), 0o644); err != nil {
		t.Fatalf("failed to create a secret file %s for test: %+v", sPath, err)
	}

	defer os.Remove(sPath) //nolint:errcheck

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		CheckDestroy: func(state *terraform.State) error {
			return testAccDockerImageDestroy(ctx, state)
		},
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_image", "testDockerImageBuildSecrets"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestMatchResourceAttr("docker_image.test", "name", contentDigestRegexp),
				),
			},
		},
	})
}

const testDockerFileExample = `
FROM python:3-bookworm

WORKDIR /app

ARG test_arg

RUN echo ${test_arg} > test_arg.txt

RUN apt-get update -qq
`

// Test for implementation of https://github.com/kreuzwerker/terraform-provider-docker/issues/401
func TestAccDockerImage_buildOutsideContext(t *testing.T) {
	ctx := context.Background()
	wd, _ := os.Getwd()
	dfPath := filepath.Join(wd, "..", "Dockerfile")
	if err := os.WriteFile(dfPath, []byte(testDockerFileExample), 0o644); err != nil {
		t.Fatalf("failed to create a Dockerfile %s for test: %+v", dfPath, err)
	}
	defer os.Remove(dfPath) //nolint:errcheck
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		CheckDestroy: func(state *terraform.State) error {
			return testAccDockerImageDestroy(ctx, state)
		},
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_image", "testDockerImageDockerfileOutsideContext"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestMatchResourceAttr("docker_image.outside_context", "name", regexp.MustCompile(`\Aoutside-context:latest\z`)),
				),
			},
		},
	})
}

func TestAccDockerImageResource_build(t *testing.T) {
	name := "tftest-dockerregistryimage:1.0"
	wd, _ := os.Getwd()
	context := strings.ReplaceAll((filepath.Join(wd, "..", "..", "scripts", "testing", "docker_registry_image_context")), "\\", "\\\\")
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_image", "testBuildDockerImageNoKeepConfig"), name, context),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("docker_image.foo", "image_id"),
				),
			},
		},
	})
}

// TestAccDockerImage_buildUlimits builds an image whose Dockerfile fails unless the ulimits of
// the build block are applied to its RUN instructions.
func TestAccDockerImage_buildUlimits(t *testing.T) {
	buildContext := t.TempDir()
	dockerfile := "FROM busybox:1.35.0\nRUN test \"$(ulimit -Sn):$(ulimit -Hn)\" = \"1024:2048\"\n"
	if err := os.WriteFile(filepath.Join(buildContext, "Dockerfile"), []byte(dockerfile), 0o644); err != nil {
		t.Fatalf("failed to write Dockerfile: %s", err)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "docker_image" "test" {
  name = "tftest-image-ulimits:1.0"
  build {
    context  = "%s"
    no_cache = true

    ulimit {
      name = "nofile"
      soft = 1024
      hard = 2048
    }
  }
}
`, strings.ReplaceAll(buildContext, "\\", "\\\\")),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("docker_image.test", "image_id"),
				),
			},
		},
	})
}

func TestAccDockerImageResource_buildxCacheFromCacheTo(t *testing.T) {
	wd, _ := os.Getwd()
	context := strings.ReplaceAll((filepath.Join(wd, "..", "..", "scripts", "testing", "docker_registry_image_context")), "\\", "\\\\")

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_image", "testAccDockerImageCacheFromCacheTo"), context, context, context, context),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("docker_image.test_cache_from", "image_id"),
				),
			},
		},
	})
}

func TestAccDockerImageResource_buildxAdditionalContexts(t *testing.T) {
	wd, _ := os.Getwd()
	context := strings.ReplaceAll((filepath.Join(wd, "..", "..", "scripts", "testing", "docker_registry_image_context")), "\\", "\\\\")
	additional_context := strings.ReplaceAll((filepath.Join(wd, "..", "..", "scripts", "testing", "buildx_additional_context")), "\\", "\\\\")

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_image", "testAccDockerImageAdditionalContexts"), context, context, additional_context),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("docker_image.test_additional_contexts", "image_id"),
				),
			},
		},
	})
}

// Test for https://github.com/kreuzwerker/terraform-provider-docker/issues/249
func TestAccDockerImageResource_whitelistDockerignore(t *testing.T) {
	name := "tftest-dockerregistryimage-whitelistdockerignore:1.0"
	wd, _ := os.Getwd()
	context := strings.ReplaceAll((filepath.Join(wd, "..", "..", "scripts", "testing", "docker_registry_image_file_whitelist_dockerignore")), "\\", "\\\\")
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_image", "testDockerImageFilePermissions"), name, context, "Dockerfile"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("docker_image.file_permissions", "image_id"),
				),
			},
		},
	})
}

// Tests for issue https://github.com/kreuzwerker/terraform-provider-docker/issues/293
// First we check if we can build the docker_registry_image resource at all
// TODO in a second step we want to check whether the file has the correct permissions
func TestAccDockerImageResource_correctFilePermissions(t *testing.T) {
	name := "tftest-dockerregistryimage-filepermissions:1.0"
	wd, _ := os.Getwd()
	context := strings.ReplaceAll((filepath.Join(wd, "..", "..", "scripts", "testing", "docker_registry_image_file_permissions")), "\\", "\\\\")
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_image", "testDockerImageFilePermissions"), name, context, "Dockerfile"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("docker_image.file_permissions", "image_id"),
				),
				// TODO another check which starts the the newly built docker image and checks the file permissions to see if they are correct
			},
		},
	})
}

// Disabling test for now as it is flaky. It runs with the legacy builder, which will be turned off at some point.
// func TestAccDockerImageResource_buildWithDockerignore(t *testing.T) {
// 	name := "tftest-dockerregistryimage-ignore:1.0"
// 	wd, _ := os.Getwd()
// 	ctx := context.Background()
// 	context := strings.ReplaceAll((filepath.Join(wd, "..", "..", "scripts", "testing", "docker_registry_image_context_dockerignore")), "\\", "\\\\")
// 	ignoredFile := context + "/to_be_ignored"
// 	expectedSha := ""

// 	resource.Test(t, resource.TestCase{
// 		PreCheck:          func() { testAccPreCheck(t) },
// 		ProviderFactories: providerFactories,
// 		Steps: []resource.TestStep{
// 			{
// 				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_image", "testBuildDockerImageNoKeepJustCache"), "one", name, context),
// 				Check: resource.ComposeTestCheckFunc(
// 					resource.TestCheckResourceAttrSet("docker_image.one", "image_id"),
// 					resource.TestCheckResourceAttrWith("docker_image.one", "image_id", func(value string) error {
// 						expectedSha = value
// 						return nil
// 					}),
// 				),
// 			},
// 			{
// 				PreConfig: func() {
// 					// create a file that should be ignored
// 					f, err := os.OpenFile(ignoredFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
// 					if err != nil {
// 						panic("failed to create test file")
// 					}
// 					f.Close() //nolint:errcheck
// 				},
// 				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_image", "testBuildDockerImageNoKeepJustCache"), "two", name, context),
// 				Check: resource.ComposeTestCheckFunc(
// 					resource.TestCheckResourceAttrWith("docker_image.two", "image_id", func(value string) error {
// 						if value != expectedSha {
// 							return fmt.Errorf("Image sha256_digest changed, expected %#v, got %#v", expectedSha, value)
// 						}
// 						return nil
// 					}),
// 				),
// 			},
// 		},
// 		CheckDestroy: func(state *terraform.State) error {
// 			return testAccDockerImageDestroy(ctx, state)
// 		},
// 	})
// }

func testAccImageCreated(resourceName string, image *image.InspectResponse) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		ctx := context.Background()
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return fmt.Errorf("Resource with name '%s' not found in state", resourceName)
		}

		if rs.Primary.ID == "" {
			return fmt.Errorf("No ID is set")
		}

		name := rs.Primary.Attributes["name"]
		// TODO mavogel: it's because we set the ID in the format:
		// d.SetId(foundImage.ID + d.Get("name").(string))
		// so we need to strip away the name
		strippedID := strings.ReplaceAll(rs.Primary.ID, name, "")

		client, err := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
		if err != nil {
			return fmt.Errorf("failed to create Docker client: %w", err)
		}
		inspectedImage, err := client.ImageInspect(ctx, strippedID)
		if err != nil {
			return fmt.Errorf("Image with ID '%s': %w", strippedID, err)
		}

		// we set the value to the pointer to be able to use the value
		// outside of the function
		*image = inspectedImage
		return nil

	}
}

func TestParseImageOptions(t *testing.T) {
	t.Run("Should parse image name with registry", func(t *testing.T) {
		expected := internalPullImageOptions{Registry: "registry.com", Repository: "image", Tag: "tag"}
		result := parseImageOptions("registry.com/image:tag")
		if !reflect.DeepEqual(expected, result) {
			t.Fatalf("Result %#v did not match expectation %#v", result, expected)
		}
	})
	t.Run("Should parse image name with registryPort", func(t *testing.T) {
		expected := internalPullImageOptions{Registry: "registry.com:8080", Repository: "image", Tag: "tag"}
		result := parseImageOptions("registry.com:8080/image:tag")
		if !reflect.DeepEqual(expected, result) {
			t.Fatalf("Result %#v did not match expectation %#v", result, expected)
		}
	})
	t.Run("Should parse image name with registry and proper repository", func(t *testing.T) {
		expected := internalPullImageOptions{Registry: "registry.com", Repository: "repo/image", Tag: "tag"}
		result := parseImageOptions("registry.com/repo/image:tag")
		if !reflect.DeepEqual(expected, result) {
			t.Fatalf("Result %#v did not match expectation %#v", result, expected)
		}
	})
	t.Run("Should parse image with no tag", func(t *testing.T) {
		expected := internalPullImageOptions{Registry: "registry.com", Repository: "repo/image", Tag: "latest"}
		result := parseImageOptions("registry.com/repo/image")
		if !reflect.DeepEqual(expected, result) {
			t.Fatalf("Result %#v did not match expectation %#v", result, expected)
		}
	})
	t.Run("Should parse image name without registry and default to docker registry", func(t *testing.T) {
		expected := internalPullImageOptions{Registry: "registry-1.docker.io", Repository: "library/image", Tag: "tag"}
		result := parseImageOptions("image:tag")
		if !reflect.DeepEqual(expected, result) {
			t.Fatalf("Result %#v did not match expectation %#v", result, expected)
		}
	})
}

func TestAccDockerImage_buildTimeout(t *testing.T) {
	ctx := context.Background()
	wd, _ := os.Getwd()

	createTimeout := time.Duration(1 * time.Second)
	buildSleep := time.Duration(2 * time.Second)
	if buildSleep < createTimeout {
		t.Errorf("assertion failed: build sleep can't be shorter than the timeout")
	}

	dfPath := filepath.Join(wd, "Dockerfile")
	dfContent := []byte(fmt.Sprintf("FROM alpine\nRUN sleep %d", int(buildSleep.Seconds())))
	if err := os.WriteFile(dfPath, dfContent, 0o644); err != nil {
		t.Fatalf("failed to create a Dockerfile %s for test: %+v", dfPath, err)
	}
	defer os.Remove(dfPath) //nolint:errcheck

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		CheckDestroy: func(state *terraform.State) error {
			return testAccDockerImageDestroy(ctx, state)
		},
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(
					loadTestConfiguration(t, RESOURCE, "docker_image", "testCreateDockerImageCreateTimeout"),
					createTimeout,
				),
				ExpectError: regexp.MustCompile("deadline exceeded"),
			},
		},
	})
}

// TestResolveDockerfilePath tests the path resolution logic for dockerfiles
func TestResolveDockerfilePath(t *testing.T) {
	// Create a temporary directory structure for testing
	tmpDir, err := os.MkdirTemp("", "terraform-docker-test")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	log.Printf("[DEBUG] working dir %s", tmpDir)
	t.Cleanup(func() {
		if err := os.RemoveAll(tmpDir); err != nil {
			t.Fatalf("Failed to cleanup temp dir %s: %v", tmpDir, err)
		}
	})

	// Create test structure:
	// tmpDir/
	//   context/
	//		 files/
	//		 		testfile.txt
	//     Dockerfile
	//     subdir/
	//       Dockerfile.sub
	//   outside/
	//     Dockerfile.outside

	contextDir := filepath.Join(tmpDir, "context")
	filesDir := filepath.Join(contextDir, "files")
	subDir := filepath.Join(contextDir, "subdir")
	outsideDir := filepath.Join(tmpDir, "outside")

	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatalf("Failed to create subdir: %v", err)
	}
	if err := os.MkdirAll(outsideDir, 0755); err != nil {
		t.Fatalf("Failed to create outside dir: %v", err)
	}
	if err := os.MkdirAll(filesDir, 0755); err != nil {
		t.Fatalf("Failed to create files dir: %v", err)
	}

	// Create test dockerfiles
	testFiles := map[string]string{
		filepath.Join(contextDir, "Dockerfile"):         "FROM alpine:latest\nCOPY files/testfile.txt /testfile.txt\n",
		filepath.Join(subDir, "Dockerfile.sub"):         "FROM alpine:latest\n",
		filepath.Join(outsideDir, "Dockerfile.outside"): "FROM alpine:latest\n",
		filepath.Join(filesDir, "testfile.txt"):         "This is a test file\n",
	}

	for path, content := range testFiles {
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatalf("Failed to create test file %s: %v", path, err)
		}
	}

	tests := []struct {
		name       string
		context    string
		dockerfile string
	}{
		{
			name:       "dockerfile in context root - relative path, context is absolute",
			context:    contextDir,
			dockerfile: "Dockerfile",
		},
		{
			name:       "dockerfile in context root - absolute path",
			context:    contextDir,
			dockerfile: filepath.Join(contextDir, "Dockerfile"),
		},
		{
			name:       "dockerfile in subdirectory - relative path",
			context:    contextDir,
			dockerfile: "subdir/Dockerfile.sub",
		},
		{
			name:       "dockerfile in subdirectory - absolute path",
			context:    contextDir,
			dockerfile: filepath.Join(subDir, "Dockerfile.sub"),
		},
		{
			name:       "dockerfile outside context - absolute path",
			context:    contextDir,
			dockerfile: filepath.Join(outsideDir, "Dockerfile.outside"),
		},
		{
			name:       "dockerfile outside context - relative path with parent",
			context:    contextDir,
			dockerfile: "../outside/Dockerfile.outside",
		},
		// {
		// 	name:               "non-existent dockerfile",
		// 	context:            contextDir,
		// 	dockerfile:         "does-not-exist"
		// },
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()

			resource.Test(t, resource.TestCase{
				PreCheck:          func() { testAccPreCheck(t) },
				ProviderFactories: providerFactories,
				CheckDestroy: func(state *terraform.State) error {
					return testAccDockerImageDestroy(ctx, state)
				},
				Steps: []resource.TestStep{
					{
						Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_image", "testDockerImageDockerfileInsideContext"), strings.ReplaceAll(tt.context, "\\", "\\\\"), strings.ReplaceAll(tt.dockerfile, "\\", "\\\\")),
						Check: resource.ComposeTestCheckFunc(
							resource.TestMatchResourceAttr("docker_image.backend", "name", regexp.MustCompile(`\Aempty:latest\z`)),
						),
					},
				},
			})
		})
	}
}
