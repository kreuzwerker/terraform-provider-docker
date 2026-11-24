package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func TestPodmanSupportsContainerUpdate(t *testing.T) {
	tests := map[string]bool{
		"4.9.3":     false,
		"3.4.4":     false,
		"5.0.0":     true,
		"5.7.0":     true,
		"5.0.0-rc1": true,
		"6.0.0-dev": true,
		"":          true,
		"unknown":   true,
	}

	for version, want := range tests {
		if got := podmanSupportsContainerUpdate(version); got != want {
			t.Errorf("expected %t for Podman '%s', got %t", want, version, got)
		}
	}
}

func TestResourceDockerContainerCustomizeDiff(t *testing.T) {
	ctx := context.Background()
	containerResource := resourceDockerContainer()

	state := &terraform.InstanceState{
		ID: "ca57135ed024889f6237ebf5b3331c1e4b8316225f5efb4d09c4fdb262c53641",
		Attributes: map[string]string{
			"id":           "ca57135ed024889f6237ebf5b3331c1e4b8316225f5efb4d09c4fdb262c53641",
			"name":         "tf-test",
			"image":        "busybox:1.35.0",
			"memory":       "256",
			"restart":      "no",
			"network_mode": "bridge",
		},
	}

	tests := []struct {
		name            string
		meta            func(t *testing.T) *ProviderConfig
		memory          int
		wantReplacement bool
	}{
		{
			name:            "Podman without the update endpoint",
			meta:            func(t *testing.T) *ProviderConfig { return newFakePodmanEngine(t).providerConfig(false) },
			memory:          512,
			wantReplacement: true,
		},
		{
			name:   "Podman without the update endpoint, nothing to update",
			meta:   func(t *testing.T) *ProviderConfig { return newFakePodmanEngine(t).providerConfig(false) },
			memory: 256,
		},
		{
			name:   "Docker",
			meta:   func(t *testing.T) *ProviderConfig { return newFakeDockerEngine(t).providerConfig(false) },
			memory: 512,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := terraform.NewResourceConfigRaw(map[string]interface{}{"name": "tf-test", "image": "busybox:1.35.0", "memory": test.memory})
			diff, err := containerResource.Diff(ctx, state, config, test.meta(t))
			if err != nil {
				t.Fatalf("failed to diff the container: %s", err)
			}
			if diff == nil || diff.Attributes["memory"] == nil {
				t.Fatalf("expected a diff with the memory attribute, got %#v", diff)
			}
			if got := diff.Attributes["memory"].RequiresNew; got != test.wantReplacement {
				t.Fatalf("expected the replacement of the container for the memory attribute to be %t, got %t", test.wantReplacement, got)
			}
		})
	}
}
