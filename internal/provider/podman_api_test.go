package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/client"
)

const (
	testPodmanImageID         = "sha256:8336f9f1d0946781f428a155536995f0d8a31209d65997e2a379a23e7a441b78"
	testPodmanManifestDigest  = "sha256:e8e5cca392e3cf056fcdb3093e7ac2bf83fcf28b3bcf5818fe8ae71cf360c231"
	testPodmanPlatformDigest  = "sha256:15f840677a5e245d9ea199eb9b026b1539208a5183621dced7b469f6aa678115"
	testPodmanImageInUseError = `{"cause":"image is in use by a container","message":"image alpine:3.16.0 is in use: image used by f40b9a054504: image is in use by a container: consider listing external containers and force-removing image","response":409}`
)

// fakeEngineAPI is a fake engine which records the requests the provider sends
// besides the ones of the daemon check and answers them with the given handler.
type fakeEngineAPI struct {
	server   *httptest.Server
	mutex    sync.Mutex
	requests []string
}

func newFakeEngineAPI(t *testing.T, apiVersion string, versionPayload string, handler http.HandlerFunc) *fakeEngineAPI {
	t.Helper()
	engine := &fakeEngineAPI{}
	engine.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Api-Version", apiVersion)
		w.Header().Set("Content-Type", "application/json")

		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/version"):
			_, _ = w.Write([]byte(versionPayload))
		default:
			request := r.Method + " " + r.URL.Path
			if r.URL.RawQuery != "" {
				request += "?" + r.URL.RawQuery
			}
			engine.mutex.Lock()
			engine.requests = append(engine.requests, request)
			engine.mutex.Unlock()
			handler(w, r)
		}
	}))
	t.Cleanup(engine.server.Close)
	return engine
}

func (e *fakeEngineAPI) recordedRequests() []string {
	e.mutex.Lock()
	defer e.mutex.Unlock()

	return append([]string(nil), e.requests...)
}

func (e *fakeEngineAPI) providerConfig() *ProviderConfig {
	return &ProviderConfig{
		DefaultConfig: &Config{
			Host: "tcp://" + strings.TrimPrefix(e.server.URL, "http://"),
		},
	}
}

func (e *fakeEngineAPI) client(t *testing.T) (*ProviderConfig, *client.Client) {
	t.Helper()
	providerConfig := e.providerConfig()
	dockerClient, err := providerConfig.MakeClient(context.Background(), nil)
	if err != nil {
		t.Fatalf("failed to create the client: %s", err)
	}

	return providerConfig, dockerClient
}

func assertRequests(t *testing.T, actual []string, expected ...string) {
	t.Helper()
	if strings.Join(actual, "\n") != strings.Join(expected, "\n") {
		t.Fatalf("expected the requests\n%s\ngot\n%s", strings.Join(expected, "\n"), strings.Join(actual, "\n"))
	}
}

func TestPodmanLibpodAPIVersion(t *testing.T) {
	testCases := []struct {
		podmanVersion string
		expected      string
	}{
		{podmanVersion: "4.9.3", expected: "4.9.3"},
		{podmanVersion: "5.7.0", expected: "5.7.0"},
		{podmanVersion: "5.8.0-dev", expected: "5.8.0"},
		{podmanVersion: "6.0.0-rc1", expected: "6.0.0"},
		{podmanVersion: "", expected: "4.0.0"},
		{podmanVersion: "unknown", expected: "4.0.0"},
	}

	for _, tc := range testCases {
		t.Run(tc.podmanVersion, func(t *testing.T) {
			if actual := podmanLibpodAPIVersion(tc.podmanVersion); actual != tc.expected {
				t.Fatalf("expected '%s', got '%s'", tc.expected, actual)
			}
		})
	}
}

func TestPodmanImageManifestDigest(t *testing.T) {
	ctx := context.Background()

	t.Run("Should read the digest from the libpod API", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.41", podmanVersionResponse, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"Id":"8336f9f1d094","Digest":"` + testPodmanManifestDigest + `"}`))
		})
		_, dockerClient := engine.client(t)

		digest, err := podmanImageManifestDigest(ctx, dockerClient, "4.9.3", testPodmanImageID)
		if err != nil {
			t.Fatalf("expected no error, got %s", err)
		}
		if digest != testPodmanManifestDigest {
			t.Fatalf("expected digest '%s', got '%s'", testPodmanManifestDigest, digest)
		}
		assertRequests(t, engine.recordedRequests(), "GET /v4.9.3/libpod/images/"+testPodmanImageID+"/json")
	})

	t.Run("Should return the message of an API error", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.41", podmanVersionResponse, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"cause":"image not known","message":"failed to find image 8336f9f1d094: image not known","response":404}`))
		})
		_, dockerClient := engine.client(t)

		_, err := podmanImageManifestDigest(ctx, dockerClient, "4.9.3", testPodmanImageID)
		if err == nil || !strings.Contains(err.Error(), "(status 404): failed to find image 8336f9f1d094: image not known") {
			t.Fatalf("expected the error of the API, got %v", err)
		}
	})

	t.Run("Should return an error for a response which is not JSON", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.41", podmanVersionResponse, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`Not Found`))
		})
		_, dockerClient := engine.client(t)

		if _, err := podmanImageManifestDigest(ctx, dockerClient, "4.9.3", testPodmanImageID); err == nil {
			t.Fatal("expected an error, got none")
		}
	})
}

func TestPodmanContainerCgroupnsMode(t *testing.T) {
	ctx := context.Background()

	t.Run("Should read the mode from the libpod API", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.41", podmanVersionResponse, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"Id":"ca57135ed024","HostConfig":{"CgroupMode":"private","Cgroups":"default"}}`))
		})
		_, dockerClient := engine.client(t)

		mode, err := podmanContainerCgroupnsMode(ctx, dockerClient, "4.9.3", "ca57135ed024")
		if err != nil {
			t.Fatalf("expected no error, got %s", err)
		}
		if mode != "private" {
			t.Fatalf("expected the mode 'private', got '%s'", mode)
		}
		assertRequests(t, engine.recordedRequests(), "GET /v4.9.3/libpod/containers/ca57135ed024/json")
	})

	t.Run("Should return the message of an API error", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.41", podmanVersionResponse, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"cause":"no such container","message":"no container with name or ID \"ca57135ed024\" found: no such container","response":404}`))
		})
		_, dockerClient := engine.client(t)

		if _, err := podmanContainerCgroupnsMode(ctx, dockerClient, "4.9.3", "ca57135ed024"); err == nil || !strings.Contains(err.Error(), "(status 404)") {
			t.Fatalf("expected the error of the API, got %v", err)
		}
	})
}

func TestPreferredImageDigest(t *testing.T) {
	ctx := context.Background()
	multipleDigests := &image.Summary{
		ID: testPodmanImageID,
		RepoDigests: []string{
			"docker.io/library/busybox@" + testPodmanPlatformDigest,
			"docker.io/library/busybox@" + testPodmanManifestDigest,
		},
	}
	libpodInspect := func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"Digest":"` + testPodmanManifestDigest + `"}`))
	}

	t.Run("Should look up the manifest digest on podman", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.41", podmanVersionResponse, libpodInspect)
		providerConfig, dockerClient := engine.client(t)

		if digest := preferredImageDigest(ctx, nil, providerConfig, dockerClient, multipleDigests); digest != testPodmanManifestDigest {
			t.Fatalf("expected digest '%s', got '%s'", testPodmanManifestDigest, digest)
		}
		assertRequests(t, engine.recordedRequests(), "GET /v4.9.3/libpod/images/"+testPodmanImageID+"/json")
	})

	t.Run("Should not ask podman if there is only one digest", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.41", podmanVersionResponse, libpodInspect)
		providerConfig, dockerClient := engine.client(t)

		singleDigest := &image.Summary{ID: testPodmanImageID, RepoDigests: multipleDigests.RepoDigests[:1]}
		if digest := preferredImageDigest(ctx, nil, providerConfig, dockerClient, singleDigest); digest != "" {
			t.Fatalf("expected no digest, got '%s'", digest)
		}
		assertRequests(t, engine.recordedRequests())
	})

	t.Run("Should never call the libpod API on docker", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.48", dockerVersionResponse, libpodInspect)
		providerConfig, dockerClient := engine.client(t)

		if digest := preferredImageDigest(ctx, nil, providerConfig, dockerClient, multipleDigests); digest != "" {
			t.Fatalf("expected no digest, got '%s'", digest)
		}
		assertRequests(t, engine.recordedRequests())
	})

	t.Run("Should fall back to no preference if podman fails", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.41", podmanVersionResponse, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		})
		providerConfig, dockerClient := engine.client(t)

		if digest := preferredImageDigest(ctx, nil, providerConfig, dockerClient, multipleDigests); digest != "" {
			t.Fatalf("expected no digest, got '%s'", digest)
		}
	})
}

func TestForceRemovePodmanImage(t *testing.T) {
	ctx := context.Background()
	foundImage := &image.Summary{
		ID:       "sha256:e66264b98777e12192600bf9b4d663655c98a090072e1bab49e233d7531d1294",
		RepoTags: []string{"docker.io/library/alpine:3.16", "docker.io/library/alpine:3.16.0"},
	}

	// the removal is never forced ('force=1'): podman would remove the containers which use the image
	t.Run("Should remove an unused image without force", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.41", podmanVersionResponse, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`[{"Untagged":"docker.io/library/alpine:3.16.0"},{"Deleted":"e66264b98777"}]`))
		})
		_, dockerClient := engine.client(t)

		if err := forceRemovePodmanImage(ctx, dockerClient, "4.9.3", "alpine:3.16.0", foundImage); err != nil {
			t.Fatalf("expected no error, got %s", err)
		}
		assertRequests(t, engine.recordedRequests(), "DELETE /v1.41/images/alpine:3.16.0?noprune=1")
	})

	t.Run("Should only untag an image which is in use by a container", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.41", podmanVersionResponse, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(testPodmanImageInUseError))
				return
			}
			w.WriteHeader(http.StatusCreated)
		})
		_, dockerClient := engine.client(t)

		if err := forceRemovePodmanImage(ctx, dockerClient, "4.9.3", "alpine:3.16.0", foundImage); err != nil {
			t.Fatalf("expected no error, got %s", err)
		}
		assertRequests(t, engine.recordedRequests(),
			"DELETE /v1.41/images/alpine:3.16.0?noprune=1",
			"POST /v4.9.3/libpod/images/"+foundImage.ID+"/untag?repo=docker.io%2Flibrary%2Falpine&tag=3.16.0",
		)
	})

	t.Run("Should return the error if the image is in use and referred to by its ID", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.41", podmanVersionResponse, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(testPodmanImageInUseError))
		})
		_, dockerClient := engine.client(t)

		err := forceRemovePodmanImage(ctx, dockerClient, "4.9.3", foundImage.ID, foundImage)
		if err == nil || !strings.Contains(err.Error(), "is in use by a container and has no tag which could be removed instead") {
			t.Fatalf("expected an error about the image being in use, got %v", err)
		}
		assertRequests(t, engine.recordedRequests(), "DELETE /v1.41/images/"+foundImage.ID+"?noprune=1")
	})

	t.Run("Should return other errors of the removal", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.41", podmanVersionResponse, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"something went wrong"}`))
		})
		_, dockerClient := engine.client(t)

		err := forceRemovePodmanImage(ctx, dockerClient, "4.9.3", "alpine:3.16.0", foundImage)
		if err == nil || !strings.Contains(err.Error(), "something went wrong") {
			t.Fatalf("expected the error of the removal, got %v", err)
		}
		assertRequests(t, engine.recordedRequests(), "DELETE /v1.41/images/alpine:3.16.0?noprune=1")
	})

	t.Run("Should return the error if the tag cannot be removed", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.41", podmanVersionResponse, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(testPodmanImageInUseError))
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"untag failed"}`))
		})
		_, dockerClient := engine.client(t)

		err := forceRemovePodmanImage(ctx, dockerClient, "4.9.3", "alpine:3.16.0", foundImage)
		if err == nil || !strings.Contains(err.Error(), "unable to untag image alpine:3.16.0") || !strings.Contains(err.Error(), "untag failed") {
			t.Fatalf("expected the error of the untag request, got %v", err)
		}
	})
}

func TestFindRepoTag(t *testing.T) {
	testCases := []struct {
		name      string
		imageName string
		repoTags  []string
		expected  string
	}{
		{
			name:      "Should find the fully qualified tag podman reports for a short name",
			imageName: "alpine:3.16.0",
			repoTags:  []string{"docker.io/library/alpine:3.16", "docker.io/library/alpine:3.16.0"},
			expected:  "docker.io/library/alpine:3.16.0",
		},
		{
			name:      "Should find the short tag docker reports",
			imageName: "alpine:3.16.0",
			repoTags:  []string{"alpine:3.16.0"},
			expected:  "alpine:3.16.0",
		},
		{
			name:      "Should find the implicit latest tag",
			imageName: "alpine",
			repoTags:  []string{"docker.io/library/alpine:latest"},
			expected:  "docker.io/library/alpine:latest",
		},
		{
			name:      "Should find a locally built image by its short name",
			imageName: "tftest-service:v1",
			repoTags:  []string{"localhost/tftest-service:v1"},
			expected:  "localhost/tftest-service:v1",
		},
		{
			name:      "Should prefer the Docker Hub name over the locally built image",
			imageName: "tftest-service:v1",
			repoTags:  []string{"localhost/tftest-service:v1", "docker.io/library/tftest-service:v1"},
			expected:  "docker.io/library/tftest-service:v1",
		},
		{
			name:      "Should find a tag in a private registry with port",
			imageName: "127.0.0.1:15000/tftest-service:v1",
			repoTags:  []string{"docker.io/library/tftest-service:v1", "127.0.0.1:15000/tftest-service:v1"},
			expected:  "127.0.0.1:15000/tftest-service:v1",
		},
		{
			name:      "Should not find a different tag",
			imageName: "alpine:3.16.0",
			repoTags:  []string{"docker.io/library/alpine:3.16"},
			expected:  "",
		},
		{
			name:      "Should not find a tag for a digest",
			imageName: "alpine@sha256:e8e5cca392e3cf056fcdb3093e7ac2bf83fcf28b3bcf5818fe8ae71cf360c231",
			repoTags:  []string{"docker.io/library/alpine:latest"},
			expected:  "",
		},
		{
			name:      "Should not find a tag for an image ID",
			imageName: testPodmanImageID,
			repoTags:  []string{"docker.io/library/alpine:latest"},
			expected:  "",
		},
		{
			name:      "Should skip entries which are no tags",
			imageName: "alpine:3.16.0",
			repoTags:  []string{"<none>:<none>", "docker.io/library/alpine@sha256:e8e5cca392e3cf056fcdb3093e7ac2bf83fcf28b3bcf5818fe8ae71cf360c231"},
			expected:  "",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if actual := findRepoTag(tc.imageName, tc.repoTags); actual != tc.expected {
				t.Fatalf("expected '%s', got '%s'", tc.expected, actual)
			}
		})
	}
}

func TestPodmanImagePush(t *testing.T) {
	ctx := context.Background()
	const authenticationRequired = "trying to reuse blob sha256:75f1d9657d88 at destination: checking whether a blob sha256:75f1d9657d88 exists in 127.0.0.1:15000/foo: authentication required"

	t.Run("Should return the error Podman 5 answers with status 500 in the format of the progress stream", func(t *testing.T) {
		var registryAuth string
		engine := newFakeEngineAPI(t, "1.41", podmanVersionResponse, func(w http.ResponseWriter, r *http.Request) {
			registryAuth = r.Header.Get("X-Registry-Auth")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"errorDetail":{"message":"` + authenticationRequired + `"},"error":"` + authenticationRequired + `"}` + "\n"))
		})
		_, dockerClient := engine.client(t)

		// the Docker client cannot read the reason of the failure
		_, err := dockerClient.ImagePush(ctx, "127.0.0.1:15000/foo:1.0", image.PushOptions{RegistryAuth: "credentials"})
		if !isUnreadableEngineError(err) {
			t.Fatalf("expected an error of the Docker client without a message, got %v", err)
		}

		err = podmanImagePush(ctx, dockerClient, "127.0.0.1:15000/foo:1.0", "credentials")
		if err == nil || err.Error() != authenticationRequired {
			t.Fatalf("expected the error '%s', got %v", authenticationRequired, err)
		}
		if registryAuth != "credentials" {
			t.Fatalf("expected the registry auth to be sent, got '%s'", registryAuth)
		}
		assertRequests(t, engine.recordedRequests(), "POST /v1.41/images/127.0.0.1:15000/foo/push?tag=1.0", "POST /v1.41/images/127.0.0.1:15000/foo/push?tag=1.0")
	})

	t.Run("Should return the error of the progress stream of a response with status 200", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.41", podmanVersionResponse, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"status":"The push refers to repository [127.0.0.1:15000/foo]"}` + "\n" + `{"errorDetail":{"message":"unauthorized"},"error":"unauthorized"}` + "\n"))
		})
		_, dockerClient := engine.client(t)

		if err := podmanImagePush(ctx, dockerClient, "127.0.0.1:15000/foo", ""); err == nil || err.Error() != "unauthorized" {
			t.Fatalf("expected the error 'unauthorized', got %v", err)
		}
		assertRequests(t, engine.recordedRequests(), "POST /v1.41/images/127.0.0.1:15000/foo/push?tag=latest")
	})

	t.Run("Should return the message of an error document", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.41", podmanVersionResponse, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"cause":"image not known","message":"failed to find image foo: image not known","response":404}`))
		})
		_, dockerClient := engine.client(t)

		if err := podmanImagePush(ctx, dockerClient, "foo:1.0", ""); err == nil || err.Error() != "failed to find image foo: image not known" {
			t.Fatalf("expected the message of the error document, got %v", err)
		}
		assertRequests(t, engine.recordedRequests(), "POST /v1.41/images/foo/push?tag=1.0")
	})

	t.Run("Should succeed if the push succeeds", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.41", podmanVersionResponse, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"status":"The push refers to repository [127.0.0.1:15000/foo]"}` + "\n" + `{"status":"1.0: digest: sha256:e8e5cca392e3 size: 527"}` + "\n"))
		})
		_, dockerClient := engine.client(t)

		if err := podmanImagePush(ctx, dockerClient, "127.0.0.1:15000/foo:1.0", ""); err != nil {
			t.Fatalf("expected no error, got %s", err)
		}
	})
}

func TestIsUnreadableEngineError(t *testing.T) {
	if isUnreadableEngineError(nil) {
		t.Fatal("expected no error not to be an unreadable engine error")
	}
	if isUnreadableEngineError(fmt.Errorf("Error response from daemon: unauthorized")) {
		t.Fatal("expected an error with a message not to be an unreadable engine error")
	}
	if !isUnreadableEngineError(fmt.Errorf("Error response from daemon: API returned a 500 (Internal Server Error) but provided no error-message")) {
		t.Fatal("expected the error of the Docker client without a message to be an unreadable engine error")
	}
}
