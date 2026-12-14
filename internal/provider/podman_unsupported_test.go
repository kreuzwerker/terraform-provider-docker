package provider

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

func TestPodmanUnsupportedMessage(t *testing.T) {
	expected := "docker_service is not supported when the provider is connected to Podman: swarm mode is unavailable"
	if actual := podmanUnsupportedMessage("docker_service", podmanNoSwarmModeReason); actual != expected {
		t.Fatalf("expected message %q, got %q", expected, actual)
	}
}

func TestPodmanUnsupportedError(t *testing.T) {
	ctx := context.Background()
	expected := "docker_plugin is not supported when the provider is connected to Podman: Docker plugins are unavailable"

	t.Run("podman", func(t *testing.T) {
		meta := newFakePodmanEngine(t).providerConfig(false)

		err := podmanUnsupportedError(ctx, nil, meta, "docker_plugin", podmanNoPluginSupportReason)
		if err == nil {
			t.Fatal("expected an error on Podman, got none")
		}
		if err.Error() != expected {
			t.Fatalf("expected error %q, got %q", expected, err.Error())
		}

		diags := podmanUnsupportedDiag(ctx, nil, meta, "docker_plugin", podmanNoPluginSupportReason)
		if len(diags) != 1 || diags[0].Severity != diag.Error || diags[0].Summary != expected {
			t.Fatalf("expected one error diagnostic %q, got %#v", expected, diags)
		}

		if err := podmanUnsupportedCustomizeDiff("docker_plugin", podmanNoPluginSupportReason)(ctx, nil, meta); err == nil || err.Error() != expected {
			t.Fatalf("expected the plan to fail with %q, got %v", expected, err)
		}
	})

	t.Run("docker", func(t *testing.T) {
		meta := newFakeDockerEngine(t).providerConfig(false)

		if err := podmanUnsupportedError(ctx, nil, meta, "docker_plugin", podmanNoPluginSupportReason); err != nil {
			t.Fatalf("expected no error on Docker, got %v", err)
		}
		if diags := podmanUnsupportedDiag(ctx, nil, meta, "docker_plugin", podmanNoPluginSupportReason); diags != nil {
			t.Fatalf("expected no diagnostics on Docker, got %#v", diags)
		}
		if err := podmanUnsupportedCustomizeDiff("docker_plugin", podmanNoPluginSupportReason)(ctx, nil, meta); err != nil {
			t.Fatalf("expected the plan to pass on Docker, got %v", err)
		}
	})

	t.Run("unknown engine is treated as docker", func(t *testing.T) {
		engine := newFakePodmanEngine(t)
		meta := engine.providerConfig(false)
		engine.server.Close()

		if err := podmanUnsupportedError(ctx, nil, meta, "docker_plugin", podmanNoPluginSupportReason); err != nil {
			t.Fatalf("expected no error if the engine cannot be detected, got %v", err)
		}
		if err := podmanUnsupportedError(ctx, nil, nil, "docker_plugin", podmanNoPluginSupportReason); err != nil {
			t.Fatalf("expected no error without provider configuration, got %v", err)
		}
	})
}

// TestPodmanUnsupportedResources checks that the resources Podman does not support fail early.
// Otherwise e.g. the 404 of the missing endpoint would silently remove them from the state on read.
func TestPodmanUnsupportedResources(t *testing.T) {
	type crudFunc func(context.Context, *schema.ResourceData, interface{}) diag.Diagnostics

	testCases := []struct {
		name     string
		schema   map[string]*schema.Schema
		config   map[string]interface{}
		funcs    map[string]crudFunc
		expected string
	}{
		{
			name:   "docker_service",
			schema: resourceDockerService().Schema,
			funcs: map[string]crudFunc{
				"create": resourceDockerServiceCreate,
				"read":   resourceDockerServiceRead,
				"update": resourceDockerServiceUpdate,
				"delete": resourceDockerServiceDelete,
			},
			expected: "docker_service is not supported when the provider is connected to Podman: swarm mode is unavailable",
		},
		{
			name:   "docker_config",
			schema: resourceDockerConfig().Schema,
			funcs: map[string]crudFunc{
				"create": resourceDockerConfigCreate,
				"read":   resourceDockerConfigRead,
				"delete": resourceDockerConfigDelete,
			},
			expected: "docker_config is not supported when the provider is connected to Podman: swarm mode is unavailable",
		},
		{
			name:   "docker_plugin",
			schema: resourceDockerPlugin().Schema,
			funcs: map[string]crudFunc{
				"create": resourceDockerPluginCreate,
				"read":   resourceDockerPluginRead,
				"update": resourceDockerPluginUpdate,
				"delete": resourceDockerPluginDelete,
			},
			expected: "docker_plugin is not supported when the provider is connected to Podman: Docker plugins are unavailable",
		},
		{
			name:   "docker_plugin data source",
			schema: dataSourceDockerPlugin().Schema,
			config: map[string]interface{}{"alias": "sample-volume-plugin:latest"},
			funcs: map[string]crudFunc{
				"read": dataSourceDockerPluginRead,
			},
			expected: "docker_plugin is not supported when the provider is connected to Podman: Docker plugins are unavailable",
		},
		{
			name:   "docker_network with overlay driver",
			schema: resourceDockerNetwork().Schema,
			config: map[string]interface{}{"name": "foo", "driver": "overlay"},
			funcs: map[string]crudFunc{
				"create": resourceDockerNetworkCreate,
			},
			expected: `driver = "overlay" of docker_network is not supported when the provider is connected to Podman: swarm mode is unavailable`,
		},
		{
			name:   "docker_network with ingress",
			schema: resourceDockerNetwork().Schema,
			config: map[string]interface{}{"name": "foo", "ingress": true},
			funcs: map[string]crudFunc{
				"create": resourceDockerNetworkCreate,
			},
			expected: "ingress = true of docker_network is not supported when the provider is connected to Podman: swarm mode is unavailable",
		},
		{
			name:   "docker_volume with cluster block",
			schema: resourceDockerVolume().Schema,
			config: map[string]interface{}{
				"name":    "foo",
				"cluster": []interface{}{map[string]interface{}{"scope": "multi"}},
			},
			funcs: map[string]crudFunc{
				"create": resourceDockerVolumeCreate,
			},
			expected: "the cluster block of docker_volume is not supported when the provider is connected to Podman: swarm mode is unavailable",
		},
	}

	for _, tc := range testCases {
		for funcName, crud := range tc.funcs {
			t.Run(tc.name+" "+funcName, func(t *testing.T) {
				config := tc.config
				if config == nil {
					config = map[string]interface{}{}
				}
				d := schema.TestResourceDataRaw(t, tc.schema, config)
				d.SetId("abc123")

				diags := crud(context.Background(), d, newFakePodmanEngine(t).providerConfig(false))
				if len(diags) != 1 || diags[0].Severity != diag.Error {
					t.Fatalf("expected one error diagnostic, got %#v", diags)
				}
				if diags[0].Summary != tc.expected {
					t.Fatalf("expected error %q, got %q", tc.expected, diags[0].Summary)
				}
				if d.Id() != "abc123" {
					t.Fatalf("expected the resource to stay in state, id is now %q", d.Id())
				}
			})
		}
	}
}

func TestPodmanUnsupportedNetworkSetting(t *testing.T) {
	testCases := []struct {
		driver   string
		ingress  bool
		expected string
	}{
		{driver: "", expected: ""},
		{driver: "bridge", expected: ""},
		{driver: "macvlan", expected: ""},
		{driver: "overlay", expected: `driver = "overlay" of docker_network`},
		{driver: "overlay", ingress: true, expected: `driver = "overlay" of docker_network`},
		{driver: "bridge", ingress: true, expected: "ingress = true of docker_network"},
	}

	for _, tc := range testCases {
		if actual := podmanUnsupportedNetworkSetting(tc.driver, tc.ingress); actual != tc.expected {
			t.Errorf("driver %q, ingress %t: expected %q, got %q", tc.driver, tc.ingress, tc.expected, actual)
		}
	}
}

// podmanUnsupportedRegexp returns the regular expression for the error of a feature Podman does
// not support. Terraform may wrap the message, so any whitespace is accepted between the words.
func podmanUnsupportedRegexp(subject string, reason string) *regexp.Regexp {
	words := strings.Fields(podmanUnsupportedMessage(subject, reason))
	for i, word := range words {
		words[i] = regexp.QuoteMeta(word)
	}

	return regexp.MustCompile(strings.Join(words, `\s+`))
}

func TestAccDockerService_unsupportedOnPodman(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t); skipIfNotPodman(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: `
				resource "docker_service" "foo" {
					name = "tftest-service-podman"
					task_spec {
						container_spec {
							image = "busybox:1.35.0"
						}
					}
				}
				`,
				ExpectError: podmanUnsupportedRegexp("docker_service", podmanNoSwarmModeReason),
			},
		},
	})
}

func TestAccDockerConfig_unsupportedOnPodman(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t); skipIfNotPodman(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: `
				resource "docker_config" "foo" {
					name = "foo-config"
					data = "Ymxhc2RzYmxhYmxhMTI0ZHNkd2VzZA=="
				}
				`,
				ExpectError: podmanUnsupportedRegexp("docker_config", podmanNoSwarmModeReason),
			},
		},
	})
}

func TestAccDockerPlugin_unsupportedOnPodman(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t); skipIfNotPodman(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config:      loadTestConfiguration(t, RESOURCE, "docker_plugin", "testAccDockerPluginMinimum"),
				ExpectError: podmanUnsupportedRegexp("docker_plugin", podmanNoPluginSupportReason),
			},
		},
	})
}

func TestAccDockerPluginDataSource_unsupportedOnPodman(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t); skipIfNotPodman(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config:      loadTestConfiguration(t, DATA_SOURCE, "docker_plugin", "testAccDockerPluginDataSourceBasic"),
				ExpectError: podmanUnsupportedRegexp("docker_plugin", podmanNoPluginSupportReason),
			},
		},
	})
}

func TestAccDockerNetwork_swarmScopedUnsupportedOnPodman(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t); skipIfNotPodman(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config:      loadTestConfiguration(t, RESOURCE, "docker_network", "testAccDockerNetworkIngressConfig"),
				ExpectError: podmanUnsupportedRegexp(`driver = "overlay" of docker_network`, podmanNoSwarmModeReason),
			},
			{
				Config: `
				resource "docker_network" "foo" {
					name    = "tftest-network-podman-ingress"
					ingress = true
				}
				`,
				ExpectError: podmanUnsupportedRegexp("ingress = true of docker_network", podmanNoSwarmModeReason),
			},
		},
	})
}

func TestAccDockerVolume_clusterUnsupportedOnPodman(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t); skipIfNotPodman(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config:      loadTestConfiguration(t, RESOURCE, "docker_volume", "testAccDockerVolumeCluster"),
				ExpectError: podmanUnsupportedRegexp("the cluster block of docker_volume", podmanNoSwarmModeReason),
			},
		},
	})
}
