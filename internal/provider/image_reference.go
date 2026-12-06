package provider

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/distribution/reference"
)

var imageIDRegexp = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// parseImageName parses an image name into a fully qualified reference.
// An image ID is not an image name, although 'sha256:<hash>' looks like a repository with a tag.
func parseImageName(imageName string) (reference.Named, error) {
	if imageIDRegexp.MatchString(imageName) {
		return nil, fmt.Errorf("'%s' is an image ID", imageName)
	}

	return reference.ParseNormalizedNamed(imageName)
}

// normalizeImageName returns the fully qualified form of an image name, so names
// can be compared independently of how the user or the engine spells them:
// 'nginx' and 'docker.io/library/nginx:latest' both become 'docker.io/library/nginx:latest'.
// Docker reports the familiar form ('nginx:latest') and Podman the fully qualified one.
// A name which is not a valid image reference, e.g. an image ID, is returned unchanged.
func normalizeImageName(imageName string) string {
	named, err := parseImageName(imageName)
	if err != nil {
		return imageName
	}

	return reference.TagNameOnly(named).String()
}

// imageNamesEqual returns true if both names refer to the same repository and tag or digest.
func imageNamesEqual(a string, b string) bool {
	return normalizeImageName(a) == normalizeImageName(b)
}

// imageRepository returns the fully qualified repository of an image name without its
// tag and digest, e.g. 'docker.io/library/nginx' for 'nginx:1.19.1'. It returns false
// if the name is not a valid image reference.
func imageRepository(imageName string) (string, bool) {
	named, err := parseImageName(imageName)
	if err != nil {
		return "", false
	}

	return named.Name(), true
}

// imageDigest returns the digest of an image name, e.g. 'sha256:36b7...' for
// 'nginx:1.19.1@sha256:36b7...'. It is empty if the name carries no digest.
func imageDigest(imageName string) string {
	named, err := parseImageName(imageName)
	if err != nil {
		return ""
	}
	if digested, ok := named.(reference.Digested); ok {
		return digested.Digest().String()
	}

	return ""
}

// isFamiliarImageName returns true if the image name is given in the short form Docker
// uses for images of the Docker Hub, e.g. 'nginx:1.19.1' or 'grafana/grafana', and
// false if it is fully qualified, e.g. 'docker.io/library/nginx:1.19.1'.
func isFamiliarImageName(imageName string) bool {
	named, err := parseImageName(imageName)
	if err != nil {
		return false
	}

	return reference.Domain(named) == "docker.io" && strings.HasPrefix(imageName, reference.FamiliarName(named))
}

// familiarizeRepoDigest shortens a fully qualified repo digest to the form Docker reports,
// e.g. 'docker.io/library/nginx@sha256:36b7...' becomes 'nginx@sha256:36b7...'.
// A value which is not a valid image reference is returned unchanged.
func familiarizeRepoDigest(repoDigest string) string {
	named, err := parseImageName(repoDigest)
	if err != nil {
		return repoDigest
	}

	return reference.FamiliarString(named)
}
