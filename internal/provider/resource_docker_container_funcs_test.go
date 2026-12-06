package provider

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/docker/docker/pkg/stdcopy"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// TestDockerContainer_DeleteMissingContainer verifies that deleting a
// container that no longer exists on the Docker daemon succeeds.
func TestDockerContainer_DeleteMissingContainer(t *testing.T) {
	meta := &ProviderConfig{
		DefaultConfig: &Config{
			// the host the provider uses by default: DOCKER_HOST, the Docker socket or a Podman socket
			Host: defaultHost(),
		},
	}

	raw := map[string]interface{}{
		"name":                  "nonexistent",
		"image":                 "sha256:deadbeef",
		"attach":                false,
		"destroy_grace_seconds": 0,
		"remove_volumes":        true,
		"rm":                    false,
	}
	d := schema.TestResourceDataRaw(t, resourceDockerContainer().Schema, raw)
	d.SetId("nonexistent_container_id")

	diags := resourceDockerContainerDelete(context.Background(), d, meta)
	if diags.HasError() {
		t.Fatalf("expected no error deleting missing container, got: %v", diags)
	}
}

func TestCopyContainerLogs_Demultiplex(t *testing.T) {
	var input bytes.Buffer
	stdoutWriter := stdcopy.NewStdWriter(&input, stdcopy.Stdout)
	stderrWriter := stdcopy.NewStdWriter(&input, stdcopy.Stderr)

	if _, err := stdoutWriter.Write([]byte("stdout\n")); err != nil {
		t.Fatalf("failed to write stdout log frame: %v", err)
	}
	if _, err := stderrWriter.Write([]byte("stderr\n")); err != nil {
		t.Fatalf("failed to write stderr log frame: %v", err)
	}

	var output bytes.Buffer
	if err := copyContainerLogs(&output, &input, false); err != nil {
		t.Fatalf("expected logs to be copied, got error: %v", err)
	}

	if got, want := output.String(), "stdout\nstderr\n"; got != want {
		t.Fatalf("unexpected logs output: got %q, want %q", got, want)
	}
}

func TestCopyContainerLogs_TTY(t *testing.T) {
	input := bytes.NewBufferString("tty-output\n")
	var output bytes.Buffer

	if err := copyContainerLogs(&output, input, true); err != nil {
		t.Fatalf("expected logs to be copied, got error: %v", err)
	}

	if got, want := output.String(), "tty-output\n"; got != want {
		t.Fatalf("unexpected logs output: got %q, want %q", got, want)
	}
}

func TestResolveUploadID(t *testing.T) {
	tests := []struct {
		name  string
		value string
		field string
		want  int
	}{
		{name: "empty", field: "owner"},
		{name: "numeric", value: "1234", field: "owner", want: 1234},
		{name: "owner name", value: "root", field: "owner", want: 0},
		{name: "group name", value: "root", field: "group", want: 0},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := resolveUploadID(test.value, test.field)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != test.want {
				t.Fatalf("expected ID %d, got %d", test.want, got)
			}
		})
	}

	if _, err := resolveUploadID("nonexistent_user_xyz", "owner"); err == nil {
		t.Fatal("expected an error for an unknown owner")
	}
	if _, err := resolveUploadID("nonexistent_group_xyz", "group"); err == nil {
		t.Fatal("expected an error for an unknown group")
	}
}

// TestDockerContainerSchema_changesAreApplied checks that the change of an attribute is never
// planned as an update which does nothing: an attribute either forces a new container, is sent to the
// engine when the container is updated or only steers the provider.
func TestDockerContainerSchema_changesAreApplied(t *testing.T) {
	appliedByUpdate := map[string]struct{}{}
	for _, attribute := range containerUpdatableAttributes {
		appliedByUpdate[attribute] = struct{}{}
	}
	// attributes which are not a setting of the container but tell the provider how to handle it
	providerOnly := map[string]struct{}{
		"attach": {}, "logs": {}, "must_run": {}, "start": {}, "wait": {}, "wait_timeout": {},
		"destroy_grace_seconds": {}, "remove_volumes": {}, "container_read_refresh_timeout_milliseconds": {},
	}

	for name, attribute := range resourceDockerContainer().Schema {
		if attribute.ForceNew || (attribute.Computed && !attribute.Optional) {
			continue
		}
		if _, ok := appliedByUpdate[name]; ok {
			continue
		}
		if _, ok := providerOnly[name]; ok {
			continue
		}
		t.Errorf("a change of '%s' is planned as an update in place, but the update of a container does not apply it", name)
	}

	for _, name := range []string{"rm", "init", "cpu_period", "cpu_quota", "tmpfs"} {
		if !resourceDockerContainer().Schema[name].ForceNew {
			t.Errorf("expected a change of '%s' to force a new container", name)
		}
	}

	// A block which forces a new container only does so when a block is added or removed. A change
	// inside of a block is the change of its attributes, which have to force the new container themselves.
	var checkNested func(path string, attributes map[string]*schema.Schema)
	checkNested = func(path string, attributes map[string]*schema.Schema) {
		for name, attribute := range attributes {
			if !attribute.ForceNew && (attribute.Optional || attribute.Required) {
				t.Errorf("a change of '%s.%s' is planned as an update in place although '%s' forces a new container", path, name, path)
			}
			if nested, ok := attribute.Elem.(*schema.Resource); ok {
				checkNested(path+"."+name, nested.Schema)
			}
		}
	}
	for name, attribute := range resourceDockerContainer().Schema {
		if nested, ok := attribute.Elem.(*schema.Resource); ok && attribute.ForceNew {
			checkNested(name, nested.Schema)
		}
	}
}

func TestStopContainer(t *testing.T) {
	ctx := context.Background()
	const pausedError = `{"cause":"container state improper","message":"container ca57135ed024 is running or paused, refusing to clean up: container state improper","response":500}`

	// newEngine returns an engine with a container which cannot be stopped while it is paused, like on Podman
	newEngine := func(t *testing.T, paused bool, canResume bool) *fakeEngineAPI {
		return newFakeEngineAPI(t, "1.41", podmanVersionResponse, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/stop") && paused:
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(pausedError))
			case strings.HasSuffix(r.URL.Path, "/stop"):
				w.WriteHeader(http.StatusNoContent)
			case strings.HasSuffix(r.URL.Path, "/unpause") && canResume:
				paused = false
				w.WriteHeader(http.StatusNoContent)
			case strings.HasSuffix(r.URL.Path, "/unpause"):
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"message":"cannot resume"}`))
			case strings.HasSuffix(r.URL.Path, "/json"):
				if paused {
					_, _ = w.Write([]byte(`{"Id":"ca57135ed024","State":{"Status":"paused","Running":true,"Paused":true}}`))
				} else {
					_, _ = w.Write([]byte(`{"Id":"ca57135ed024","State":{"Status":"running","Running":true,"Paused":false}}`))
				}
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})
	}

	t.Run("Should stop a running container", func(t *testing.T) {
		engine := newEngine(t, false, true)
		_, dockerClient := engine.client(t)

		if err := stopContainer(ctx, dockerClient, "ca57135ed024", 3); err != nil {
			t.Fatalf("expected no error, got %s", err)
		}
		assertRequests(t, engine.recordedRequests(), "POST /v1.41/containers/ca57135ed024/stop?t=3")
	})

	t.Run("Should resume a paused container to stop it", func(t *testing.T) {
		engine := newEngine(t, true, true)
		_, dockerClient := engine.client(t)

		if err := stopContainer(ctx, dockerClient, "ca57135ed024", 3); err != nil {
			t.Fatalf("expected no error, got %s", err)
		}
		assertRequests(t, engine.recordedRequests(),
			"POST /v1.41/containers/ca57135ed024/stop?t=3",
			"GET /v1.41/containers/ca57135ed024/json",
			"POST /v1.41/containers/ca57135ed024/unpause",
			"POST /v1.41/containers/ca57135ed024/stop?t=3",
		)
	})

	t.Run("Should report why a paused container was not stopped", func(t *testing.T) {
		engine := newEngine(t, true, false)
		_, dockerClient := engine.client(t)

		err := stopContainer(ctx, dockerClient, "ca57135ed024", 3)
		if err == nil || !strings.Contains(err.Error(), "refusing to clean up") || !strings.Contains(err.Error(), "the container is paused and could not be resumed") {
			t.Fatalf("expected the error of the stop and of the resume, got %v", err)
		}
	})
}

func TestContainerUpdateMemorySwap(t *testing.T) {
	const megabyte = 1024 * 1024
	tests := []struct {
		memory     int
		memorySwap int
		want       int64
	}{
		{memory: 0, memorySwap: 0, want: 0},
		{memory: 64, memorySwap: 256, want: 256 * megabyte},
		{memory: 0, memorySwap: 256, want: 256 * megabyte},
		// unlimited swap
		{memory: 64, memorySwap: -1, want: -1},
		// the default of the engines for a container with a memory limit only
		{memory: 64, memorySwap: 0, want: 128 * megabyte},
	}

	for _, test := range tests {
		if got := containerUpdateMemorySwap(test.memory, test.memorySwap); got != test.want {
			t.Errorf("expected the swap limit %d for memory %d and memory_swap %d, got %d", test.want, test.memory, test.memorySwap, got)
		}
	}
}
