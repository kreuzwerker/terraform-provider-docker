package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/distribution/reference"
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
	statusCode, body, err := podmanAPIRequest(ctx, dockerClient, method, "/v"+podmanLibpodAPIVersion(podmanVersion)+"/libpod"+path, query, nil)
	if err != nil {
		return nil, err
	}

	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		var apiError struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(body, &apiError); err == nil && apiError.Message != "" {
			return nil, fmt.Errorf("error response from the Podman API (status %d): %s", statusCode, apiError.Message)
		}
		return nil, fmt.Errorf("error response from the Podman API (status %d)", statusCode)
	}

	return body, nil
}

// podmanAPIRequest sends a request to the API of Podman through the dialer of the Docker client
// and returns the status code and the body of the response.
func podmanAPIRequest(ctx context.Context, dockerClient *client.Client, method string, path string, query url.Values, header http.Header) (int, []byte, error) {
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
		Path:     path,
		RawQuery: query.Encode(),
	}
	request, err := http.NewRequestWithContext(ctx, method, requestURL.String(), nil)
	if err != nil {
		return 0, nil, fmt.Errorf("error creating Podman API request: %w", err)
	}
	for name, values := range header {
		request.Header[name] = values
	}

	response, err := httpClient.Do(request)
	if err != nil {
		return 0, nil, fmt.Errorf("error sending Podman API request: %w", err)
	}
	defer response.Body.Close() //nolint:errcheck

	body, err := io.ReadAll(response.Body)
	if err != nil {
		return 0, nil, fmt.Errorf("error reading Podman API response: %w", err)
	}

	return response.StatusCode, body, nil
}

// isUnreadableEngineError returns true if the Docker client could not find an error message in
// the error response of the engine.
func isUnreadableEngineError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "but provided no error-message")
}

// podmanImagePush pushes an image like ImagePush of the Docker client and returns the error
// of the engine. Podman 5 answers a failed push with status 500 and a body in the format of the
// progress stream. The Docker client expects an error document for such a status and only
// reports "API returned a 500 (Internal Server Error) but provided no error-message", so the
// reason, e.g. "authentication required", is lost. registryAuth is the value of the
// 'X-Registry-Auth' header.
func podmanImagePush(ctx context.Context, dockerClient *client.Client, imageName string, registryAuth string) error {
	named, err := parseImageName(imageName)
	if err != nil {
		return fmt.Errorf("error parsing image name %s: %w", imageName, err)
	}

	query := url.Values{}
	if tagged, ok := reference.TagNameOnly(named).(reference.Tagged); ok {
		query.Set("tag", tagged.Tag())
	}
	header := http.Header{}
	if registryAuth != "" {
		header.Set("X-Registry-Auth", registryAuth)
	}

	statusCode, body, err := podmanAPIRequest(ctx, dockerClient, http.MethodPost, "/v"+dockerClient.ClientVersion()+"/images/"+reference.FamiliarName(named)+"/push", query, header)
	if err != nil {
		return err
	}

	// the body is a stream of JSON documents, one for each progress or error message
	decoder := json.NewDecoder(bytes.NewReader(body))
	for decoder.More() {
		var message struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		if err := decoder.Decode(&message); err != nil {
			break
		}
		if message.Error != "" {
			return errors.New(message.Error)
		}
		if message.Message != "" && statusCode >= http.StatusMultipleChoices {
			return errors.New(message.Message)
		}
	}

	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("error response from the Podman API (status %d)", statusCode)
	}

	return nil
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

// podmanContainerCgroupnsMode returns the mode of the cgroup namespace of a container, e.g. 'host'
// or 'private'. The Docker compatible API of Podman does not report it.
func podmanContainerCgroupnsMode(ctx context.Context, dockerClient *client.Client, podmanVersion string, containerID string) (string, error) {
	body, err := podmanLibpodRequest(ctx, dockerClient, podmanVersion, http.MethodGet, "/containers/"+containerID+"/json", nil)
	if err != nil {
		return "", err
	}

	var inspect struct {
		HostConfig struct {
			CgroupMode string `json:"CgroupMode"`
		} `json:"HostConfig"`
	}
	if err := json.Unmarshal(body, &inspect); err != nil {
		return "", fmt.Errorf("error parsing Podman container inspect response: %w", err)
	}

	return inspect.HostConfig.CgroupMode, nil
}

// podmanUntagImage removes a single tag from an image without removing the image itself.
func podmanUntagImage(ctx context.Context, dockerClient *client.Client, podmanVersion string, imageID string, repository string, tag string) error {
	query := url.Values{}
	query.Set("repo", repository)
	query.Set("tag", tag)

	_, err := podmanLibpodRequest(ctx, dockerClient, podmanVersion, http.MethodPost, "/images/"+imageID+"/untag", query)
	return err
}
