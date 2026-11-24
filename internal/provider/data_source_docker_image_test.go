package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

var imageRepoDigestRegexp = regexp.MustCompile(`^.*@sha256:[A-Fa-f0-9]+$`)
var imageNameWithTagAndDigestRegexp = regexp.MustCompile(`^.*:.*@sha256:[A-Fa-f0-9]+$`)

func TestAccDockerImageDataSource_withSpecificTag(t *testing.T) {
	ctx := context.Background()
	imageName := "busybox:1.34.0"

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			pullImageForTest(t, imageName)
		},
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, DATA_SOURCE, "docker_image", "testAccDockerImageDataSourceWithSpecificTag"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("data.docker_image.foo", "name", imageName),
					resource.TestCheckResourceAttr("data.docker_image.foo", "repo_digest", "busybox@sha256:e8e5cca392e3cf056fcdb3093e7ac2bf83fcf28b3bcf5818fe8ae71cf360c231"),
				),
			},
		},
		CheckDestroy: func(state *terraform.State) error {
			return removeImageForTest(ctx, state, imageName)
		},
	})
}

func TestAccDockerImageDataSource_withDefaultTag(t *testing.T) {
	ctx := context.Background()
	imageName := "busybox"

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			pullImageForTest(t, imageName)
		},
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, DATA_SOURCE, "docker_image", "testAccDockerImageDataSourceWithDefaultTag"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("data.docker_image.foo", "name", imageName),
					resource.TestMatchResourceAttr("data.docker_image.foo", "repo_digest", imageRepoDigestRegexp),
				),
			},
		},
		CheckDestroy: func(state *terraform.State) error {
			return removeImageForTest(ctx, state, imageName)
		},
	})
}

func TestAccDockerImageDataSource_withSha256Digest(t *testing.T) {
	ctx := context.Background()
	imageName := "busybox@sha256:8c40df61d40166f5791f44b3d90b77b4c7f59ed39a992fd9046886d3126ffa68"

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			pullImageForTest(t, imageName)
		},
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, DATA_SOURCE, "docker_image", "testAccDockerImageDataSourceWithSha256Digest"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("data.docker_image.foo", "name", imageName),
					resource.TestMatchResourceAttr("data.docker_image.foo", "repo_digest", imageRepoDigestRegexp),
				),
			},
		},
		CheckDestroy: func(state *terraform.State) error {
			return removeImageForTest(ctx, state, imageName)
		},
	})
}
func TestAccDockerImageDataSource_withTagAndSha256Digest(t *testing.T) {
	ctx := context.Background()
	imageName := "busybox:1.35.0@sha256:8c40df61d40166f5791f44b3d90b77b4c7f59ed39a992fd9046886d3126ffa68"

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			pullImageForTest(t, imageName)
		},
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, DATA_SOURCE, "docker_image", "testAccDockerImageDataSourceWithTagAndSha256Digest"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("data.docker_image.foo", "name", imageName),
					resource.TestMatchResourceAttr("data.docker_image.foo", "repo_digest", imageRepoDigestRegexp),
				),
			},
		},
		CheckDestroy: func(state *terraform.State) error {
			return removeImageForTest(ctx, state, imageName)
		},
	})
}

func TestAccDockerImageDataSource_withNonExistentImage(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: `
				data "docker_image" "foo" {
					name = "image-does-not-exist"
				}
				`,
				ExpectError: regexp.MustCompile(`.*did not find docker image.*`),
			},
			{
				Config: `
				data "docker_image" "foo" {
					name = "nginx:tag-does-not-exist"
				}
				`,
				ExpectError: regexp.MustCompile(`.*did not find docker image.*`),
			},
			{
				Config: `
				data "docker_image" "foo" {
					name = "nginx@sha256:3614ca5eacf0a3a1bcc361c939202a974b4902b9334ff36eb29ffe9011aaad83"
				}
				`,
				ExpectError: regexp.MustCompile(`.*did not find docker image.*`),
			},
			{
				Config: `
				data "docker_image" "foo" {
					name = "nginx:1.19.1@sha256:3614ca5eacf0a3a1bcc361c939202a974b4902b9334ff36eb29ffe9011aaad83"
				}
				`,
				ExpectError: regexp.MustCompile(`.*did not find docker image.*`),
			},
		},
	})
}

func TestDetermineRepoDigest(t *testing.T) {
	const (
		manifestListDigest = "sha256:e8e5cca392e3cf056fcdb3093e7ac2bf83fcf28b3bcf5818fe8ae71cf360c231"
		platformDigest     = "sha256:15f840677a5e245d9ea199eb9b026b1539208a5183621dced7b469f6aa678115"
		registryDigest     = "sha256:a5a1e8e5148de5ebc9697b64e4edb2296b5aac1f05def82efdc00ccb7b457171"
	)
	// Podman sorts the digests, so the one of the manifest list is not always the first one
	podmanDigests := []string{"docker.io/library/busybox@" + platformDigest, "docker.io/library/busybox@" + manifestListDigest}

	testCases := []struct {
		name            string
		imageName       string
		repoDigests     []string
		preferredDigest string
		expected        string
	}{
		{
			name:      "Should return an empty digest for an image without digests",
			imageName: "busybox:1.34.0",
			expected:  "",
		},
		{
			name:        "Should return the only digest docker reports",
			imageName:   "busybox:1.34.0",
			repoDigests: []string{"busybox@" + manifestListDigest},
			expected:    "busybox@" + manifestListDigest,
		},
		{
			name:        "Should keep the short form docker reports for a fully qualified name",
			imageName:   "docker.io/library/busybox:1.34.0",
			repoDigests: []string{"busybox@" + manifestListDigest},
			expected:    "busybox@" + manifestListDigest,
		},
		{
			name:        "Should return the only digest although it is from another repository",
			imageName:   "tftest-local-tag:1.0",
			repoDigests: []string{"busybox@" + manifestListDigest},
			expected:    "busybox@" + manifestListDigest,
		},
		{
			name:        "Should return the digest of the registry of the image name",
			imageName:   "127.0.0.1:15000/busybox:1.34.0",
			repoDigests: []string{"busybox@" + manifestListDigest, "127.0.0.1:15000/busybox@" + registryDigest},
			expected:    "127.0.0.1:15000/busybox@" + registryDigest,
		},
		{
			name:        "Should return the digest of the Docker Hub for a short name",
			imageName:   "busybox:1.34.0",
			repoDigests: []string{"127.0.0.1:15000/busybox@" + registryDigest, "busybox@" + manifestListDigest},
			expected:    "busybox@" + manifestListDigest,
		},
		{
			name:        "Should not confuse repositories with the same prefix",
			imageName:   "busybox",
			repoDigests: []string{"busybox-custom@" + registryDigest, "busybox@" + manifestListDigest},
			expected:    "busybox@" + manifestListDigest,
		},
		{
			name:        "Should fall back to the first digest if no repository matches",
			imageName:   "tftest-local-tag:1.0",
			repoDigests: []string{"127.0.0.1:15000/busybox@" + registryDigest, "busybox@" + manifestListDigest},
			expected:    "127.0.0.1:15000/busybox@" + registryDigest,
		},
		{
			name:        "Should fall back to the first digest for an image ID",
			imageName:   "sha256:8336f9f1d0946781f428a155536995f0d8a31209d65997e2a379a23e7a441b78",
			repoDigests: []string{"127.0.0.1:15000/busybox@" + registryDigest, "busybox@" + manifestListDigest},
			expected:    "127.0.0.1:15000/busybox@" + registryDigest,
		},
		{
			name:            "Should return the preferred digest podman reports in the spelling of a short name",
			imageName:       "busybox:1.34.0",
			repoDigests:     podmanDigests,
			preferredDigest: manifestListDigest,
			expected:        "busybox@" + manifestListDigest,
		},
		{
			name:            "Should keep the spelling of a fully qualified name on podman",
			imageName:       "docker.io/library/busybox:1.34.0",
			repoDigests:     podmanDigests,
			preferredDigest: manifestListDigest,
			expected:        "docker.io/library/busybox@" + manifestListDigest,
		},
		{
			name:        "Should return the first digest of the repository without a preference",
			imageName:   "busybox:1.34.0",
			repoDigests: podmanDigests,
			expected:    "busybox@" + platformDigest,
		},
		{
			name:            "Should ignore a preferred digest which is not reported for the repository",
			imageName:       "busybox:1.34.0",
			repoDigests:     podmanDigests,
			preferredDigest: registryDigest,
			expected:        "busybox@" + platformDigest,
		},
		{
			name:            "Should return the digest the image name is pinned to",
			imageName:       "busybox@" + platformDigest,
			repoDigests:     podmanDigests,
			preferredDigest: manifestListDigest,
			expected:        "busybox@" + platformDigest,
		},
		{
			name:            "Should return the digest the image name with tag is pinned to",
			imageName:       "busybox:1.34.0@" + manifestListDigest,
			repoDigests:     podmanDigests,
			preferredDigest: platformDigest,
			expected:        "busybox@" + manifestListDigest,
		},
		{
			name:            "Should only consider the digests of the repository on podman",
			imageName:       "127.0.0.1:15000/busybox:1.34.0",
			repoDigests:     append([]string{"127.0.0.1:15000/busybox@" + registryDigest}, podmanDigests...),
			preferredDigest: manifestListDigest,
			expected:        "127.0.0.1:15000/busybox@" + registryDigest,
		},
		{
			name:        "Should keep the localhost prefix podman uses for locally built images",
			imageName:   "tftest-local:1.0",
			repoDigests: []string{"localhost/tftest-local@" + registryDigest},
			expected:    "localhost/tftest-local@" + registryDigest,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			actual := determineRepoDigest(tc.imageName, &image.Summary{RepoDigests: tc.repoDigests}, tc.preferredDigest)
			if actual != tc.expected {
				t.Fatalf("expected '%s', got '%s'", tc.expected, actual)
			}
		})
	}
}

// Helpers
func pullImageForTest(t *testing.T, imageName string) {
	cmd := testAccContainerCLI(t, "pull", imageName)
	if err := cmd.Run(); err != nil {
		t.Fatalf("Failed to pull image '%s': %s", imageName, err)
	}
}

func removeImageForTest(ctx context.Context, s *terraform.State, imageName string) error {
	client, err := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to create Docker client: %w", err)
	}

	// for images with tag and digest like e.g.
	// 'nginx:1.19.1@sha256:36b74457bccb56fbf8b05f79c85569501b721d4db813b684391d63e02287c0b2'
	// no image is found. This is why we strip the tag to remain with
	// 'nginx@sha256:36b74457bccb56fbf8b05f79c85569501b721d4db813b684391d63e02287c0b2'
	if imageNameWithTagAndDigestRegexp.MatchString(imageName) {
		tagStartIndex := strings.Index(imageName, ":")
		digestStartIndex := strings.Index(imageName, "@")
		imageName = imageName[:tagStartIndex] + imageName[digestStartIndex:]
	}

	filters := filters.NewArgs()
	filters.Add("reference", imageName)
	images, err := client.ImageList(ctx, image.ListOptions{
		Filters: filters,
	})
	if err != nil {
		return err
	}
	if len(images) == 0 {
		return fmt.Errorf("did not find any image with name '%s' to delete", imageName)
	}

	for _, currentImage := range images {
		_, err := client.ImageRemove(ctx, currentImage.ID, image.RemoveOptions{
			Force: true,
		})
		if err != nil {
			return fmt.Errorf("failed to remove image with ID '%s'", currentImage.ID)
		}
	}

	return nil
}
