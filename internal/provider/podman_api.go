package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"

	"github.com/docker/docker/client"
)

// podmanMinLibpodAPIVersion is the libpod API version which is requested
// if the version of the Podman engine is unknown.
const podmanMinLibpodAPIVersion = "4.0.0"

var podmanVersionNumberRegexp = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*`)

// podmanLibpodAPIVersion returns the version to use in the path of the native (libpod) API
// of Podman. Podman always accepts its own version, a suffix like '-dev' is not part of the path.
func podmanLibpodAPIVersion(podmanVersion string) string {
	if version := podmanVersionNumberRegexp.FindString(podmanVersion); version != "" {
		return version
	}

	return podmanMinLibpodAPIVersion
}

// podmanLibpodRequest sends a request to the native (libpod) API of Podman, which serves the few
// things the Docker compatible API has no equivalent for. The Docker client is only able to talk
// to the Docker compatible endpoints, but its dialer is reused, so the request takes exactly the
// same way to the engine (unix socket, TCP, TLS or SSH) as every other call of the provider.
// It returns the body of a successful response.
func podmanLibpodRequest(ctx context.Context, dockerClient *client.Client, podmanVersion string, method string, path string, query url.Values) ([]byte, error) {
	dial := dockerClient.Dialer()
	httpClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _ string, _ string) (net.Conn, error) {
				return dial(ctx)
			},
			DisableKeepAlives: true,
		},
	}

	// the host is only used for the 'Host' header, the connection is made by the dialer of the Docker client
	requestURL := url.URL{
		Scheme:   "http",
		Host:     "podman",
		Path:     "/v" + podmanLibpodAPIVersion(podmanVersion) + "/libpod" + path,
		RawQuery: query.Encode(),
	}
	request, err := http.NewRequestWithContext(ctx, method, requestURL.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("error creating Podman API request: %w", err)
	}

	response, err := httpClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("error sending Podman API request: %w", err)
	}
	defer response.Body.Close() //nolint:errcheck

	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("error reading Podman API response: %w", err)
	}

	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		var apiError struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(body, &apiError); err == nil && apiError.Message != "" {
			return nil, fmt.Errorf("error response from the Podman API (status %d): %s", response.StatusCode, apiError.Message)
		}
		return nil, fmt.Errorf("error response from the Podman API (status %d)", response.StatusCode)
	}

	return body, nil
}

// podmanImageManifestDigest returns the digest of the manifest the image was pulled by. For a
// multi-platform image this is the digest of the manifest list, which is the digest a registry
// and Docker report for the image. The Docker compatible API of Podman only returns it as one
// of several unordered repo digests.
func podmanImageManifestDigest(ctx context.Context, dockerClient *client.Client, podmanVersion string, imageID string) (string, error) {
	body, err := podmanLibpodRequest(ctx, dockerClient, podmanVersion, http.MethodGet, "/images/"+imageID+"/json", nil)
	if err != nil {
		return "", err
	}

	var inspect struct {
		Digest string `json:"Digest"`
	}
	if err := json.Unmarshal(body, &inspect); err != nil {
		return "", fmt.Errorf("error parsing Podman image inspect response: %w", err)
	}

	return inspect.Digest, nil
}

// podmanUntagImage removes a single tag from an image without removing the image itself.
func podmanUntagImage(ctx context.Context, dockerClient *client.Client, podmanVersion string, imageID string, repository string, tag string) error {
	query := url.Values{}
	query.Set("repo", repository)
	query.Set("tag", tag)

	_, err := podmanLibpodRequest(ctx, dockerClient, podmanVersion, http.MethodPost, "/images/"+imageID+"/untag", query)
	return err
}
