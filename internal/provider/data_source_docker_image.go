package provider

import (
	"context"
	"log"
	"strings"

	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/client"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

func dataSourceDockerImage() *schema.Resource {
	return &schema.Resource{
		Description: "`docker_image` provides details about a specific Docker Image which need to be present on the Docker Host",

		ReadContext: dataSourceDockerImageRead,

		Schema: map[string]*schema.Schema{
			"name": {
				Type:        schema.TypeString,
				Description: "The name of the Docker image, including any tags or SHA256 repo digests.",
				Required:    true,
			},
			"repo_digest": {
				Type:        schema.TypeString,
				Description: "The image sha256 digest in the form of `repo[:tag]@sha256:<hash>`. It may be empty in the edge case where the local image was pulled from a repo, tagged locally, and then referred to in the data source by that local name/tag.",
				Computed:    true,
			},
		},
	}
}

func dataSourceDockerImageRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	client, err := meta.(*ProviderConfig).MakeClient(ctx, d)
	if err != nil {
		return diag.Errorf("failed to create Docker client: %v", err)
	}

	var data Data
	if err := fetchLocalImages(ctx, &data, client); err != nil {
		return diag.Errorf("Error reading docker image list: %s", err)
	}
	imageName := d.Get("name").(string)

	foundImage, err := searchLocalImages(ctx, client, data, imageName)
	if err != nil {
		return diag.Errorf("dataSourceDockerImageRead: error looking up local image %q: %s", imageName, err)
	}
	if foundImage == nil {
		return diag.Errorf("did not find docker image '%s'", imageName)
	}

	repoDigest := determineRepoDigest(imageName, foundImage, preferredImageDigest(ctx, d, meta, client, foundImage))

	d.SetId(foundImage.ID)
	d.Set("name", imageName)
	d.Set("repo_digest", repoDigest)

	return nil
}

// determineRepoDigest determines the repo digest for a local image name.
// It will always return a digest and if none was found it returns an empty string.
// See https://github.com/kreuzwerker/terraform-provider-docker/pull/212#discussion_r646025706 for details
//
// preferredDigest is the digest ('sha256:<hash>') to choose if the image has several digests
// in the repository of the image name. It may be empty.
func determineRepoDigest(imageName string, imageToQuery *image.Summary, preferredDigest string) string {
	// the edge case where the local image was pulled from a repo, tagged locally,
	// and then referred to in the data source by that local name/tag...
	if len(imageToQuery.RepoDigests) == 0 {
		return ""
	}

	// the image name is e.g. nginx:1.19.1 or 127.0.0.1:15000/nginx:1.19.1 and the digests are
	// "RepoDigests": [
	//     "127.0.0.1:15000/nginx@sha256:a5a1e8e5148de5ebc9697b64e4edb2296b5aac1f05def82efdc00ccb7b457171",
	//     "nginx@sha256:36b74457bccb56fbf8b05f79c85569501b721d4db813b684391d63e02287c0b2"
	// ],
	// when the same image is in multiple registries. Docker reports the digests of images from the
	// Docker Hub in the short form above, Podman reports them fully qualified (docker.io/library/nginx@sha256:...).
	// So the repositories are compared in their fully qualified form.
	candidates := make([]string, 0, len(imageToQuery.RepoDigests))
	if repository, ok := imageRepository(imageName); ok {
		for _, repoDigest := range imageToQuery.RepoDigests {
			if digestRepository, ok := imageRepository(repoDigest); ok && digestRepository == repository {
				candidates = append(candidates, repoDigest)
			}
		}
	}

	if len(candidates) == 0 {
		// we have to strip a possible tag because the digests do not contain it
		imageNameWithoutTag := imageName
		tagColonIndex := strings.Index(imageName, ":")
		// we have a tag
		if tagColonIndex != -1 {
			imageNameWithoutTag = imageName[:tagColonIndex]
		}

		// we look explicitly at the beginning of the digest
		for _, repoDigest := range imageToQuery.RepoDigests {
			if strings.HasPrefix(repoDigest, imageNameWithoutTag) {
				candidates = append(candidates, repoDigest)
				break
			}
		}
	}

	if len(candidates) == 0 {
		// another edge case where the image was pulled from somewhere, pushed somewhere else,
		// but the tag being referenced in the data is that local-only tag
		if len(imageToQuery.RepoDigests) > 1 {
			log.Printf("[WARN] could not determine repo digest for image name '%s' and repo digests: %v. Will fall back to '%s'", imageName, imageToQuery.RepoDigests, imageToQuery.RepoDigests[0])
		}
		return imageToQuery.RepoDigests[0]
	}

	// Podman lists the digest of the manifest list next to the one of the platform specific manifest.
	// The digest the image name is pinned to wins, followed by the preferred one.
	repoDigest := candidates[0]
	for _, digest := range []string{preferredDigest, imageDigest(imageName)} {
		if digest == "" {
			continue
		}
		for _, candidate := range candidates {
			if strings.HasSuffix(candidate, "@"+digest) {
				repoDigest = candidate
			}
		}
	}

	// keep the spelling of the image name: Podman qualifies 'nginx' as 'docker.io/library/nginx'
	if isFamiliarImageName(imageName) {
		return familiarizeRepoDigest(repoDigest)
	}
	return repoDigest
}

// preferredImageDigest returns the digest to choose as repo digest if the engine reports several
// digests for an image. Docker reports the digest the image was pulled by, which is the digest
// of the manifest list for a multi-platform image. Podman additionally reports the digest of the
// platform specific manifest, so the one matching Docker and the registry has to be looked up.
func preferredImageDigest(ctx context.Context, d daemonSettings, meta interface{}, client *client.Client, imageToQuery *image.Summary) string {
	if len(imageToQuery.RepoDigests) < 2 || !isPodman(ctx, d, meta) {
		return ""
	}

	digest, err := podmanImageManifestDigest(ctx, client, podmanVersion(ctx, d, meta), imageToQuery.ID)
	if err != nil {
		log.Printf("[WARN] could not determine the manifest digest of image '%s': %s", imageToQuery.ID, err)
		return ""
	}

	return digest
}
