package provider

import (
	"bytes"
	"context"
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
}
