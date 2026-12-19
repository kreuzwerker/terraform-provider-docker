package provider

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/docker/docker/api/types/network"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func TestAccDockerNetwork_basic(t *testing.T) {
	var n network.Inspect
	resourceName := "docker_network.foo"

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_network", "testAccDockerNetworkConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccNetwork(resourceName, &n),
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_network", "testAccDockerNetworkConfig"),
				PlanOnly: true,
			},
			{
				ResourceName:      resourceName,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func TestAccDockerNetwork_full(t *testing.T) {
	var n network.Inspect
	resourceName := "docker_network.foo"

	testCheckNetworkInspect := func(*terraform.State) error {
		if n.Scope == "" || n.Scope != "local" {
			return fmt.Errorf("Network Scope is wrong: %v", n.Scope)
		}

		if n.Driver == "" || n.Driver != "bridge" {
			return fmt.Errorf("Network Driver is wrong: %v", n.Driver)
		}

		if n.EnableIPv6 != false {
			return fmt.Errorf("Network EnableIPv6 is wrong: %v", n.EnableIPv6)
		}

		// Podman always reports its IPAM driver as an option and the gateway it generated
		expectedGateway := ""
		if testAccIsPodman(t) {
			expectedGateway = "10.0.1.1"
		}
		if n.IPAM.Driver == "" ||
			(n.IPAM.Options != nil && !testAccIsPodman(t)) ||
			len(n.IPAM.Config) != 1 ||
			n.IPAM.Config[0].Gateway != expectedGateway ||
			n.IPAM.Config[0].IPRange != "" ||
			n.IPAM.Config[0].AuxAddress != nil ||
			n.IPAM.Config[0].Subnet != "10.0.1.0/24" ||
			n.IPAM.Driver != "default" {
			return fmt.Errorf("Network IPAM is wrong: %v", n.IPAM)
		}

		if n.Internal != true {
			return fmt.Errorf("Network Internal is wrong: %v", n.Internal)
		}

		if n.Attachable != false {
			return fmt.Errorf("Network Attachable is wrong: %v", n.Attachable)
		}

		if n.Ingress != false {
			return fmt.Errorf("Network Ingress is wrong: %v", n.Ingress)
		}

		if n.ConfigFrom.Network != "" {
			return fmt.Errorf("Network ConfigFrom is wrong: %v", n.ConfigFrom)
		}

		if n.ConfigOnly != false {
			return fmt.Errorf("Network ConfigOnly is wrong: %v", n.ConfigOnly)
		}

		if n.Containers == nil || len(n.Containers) != 0 {
			return fmt.Errorf("Network Containers is wrong: %v", n.Containers)
		}

		if n.Options == nil || len(n.Options) != 0 {
			return fmt.Errorf("Network Options is wrong: %v", n.Options)
		}

		if n.Labels == nil ||
			len(n.Labels) != 2 ||
			!mapEquals("com.docker.compose.network", "foo", n.Labels) ||
			!mapEquals("com.docker.compose.project", "test", n.Labels) {
			return fmt.Errorf("Network Labels is wrong: %v", n.Labels)
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_network", "testAccDockerNetworkConfigFull"),
				Check: resource.ComposeTestCheckFunc(
					testAccNetwork(resourceName, &n),
					testCheckNetworkInspect,
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_network", "testAccDockerNetworkConfigFull"),
				PlanOnly: true,
			},
			{
				ResourceName:      resourceName,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TODO mavogel: add full network config test in #74 (import resources)

func testAccNetwork(n string, networkToCheck *network.Inspect) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		ctx := context.Background()
		rs, ok := s.RootModule().Resources[n]
		if !ok {
			return fmt.Errorf("Not found: %s", n)
		}

		if rs.Primary.ID == "" {
			return fmt.Errorf("No ID is set")
		}

		client, err := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
		if err != nil {
			return fmt.Errorf("failed to create Docker client: %w", err)
		}
		networks, err := client.NetworkList(ctx, network.ListOptions{})
		if err != nil {
			return err
		}

		for _, n := range networks {
			if n.ID == rs.Primary.ID {
				inspected, err := client.NetworkInspect(ctx, n.ID, network.InspectOptions{})
				if err != nil {
					return fmt.Errorf("Network could not be obtained: %s", err)
				}
				*networkToCheck = inspected
				return nil
			}
		}

		return fmt.Errorf("Network not found: %s", rs.Primary.ID)
	}
}

func TestAccDockerNetwork_internal(t *testing.T) {
	var n network.Inspect
	resourceName := "docker_network.foo"

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_network", "testAccDockerNetworkInternalConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccNetwork(resourceName, &n),
					testAccNetworkInternal(&n, true),
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_network", "testAccDockerNetworkInternalConfig"),
				PlanOnly: true,
			},
			{
				ResourceName:      resourceName,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func testAccNetworkInternal(network *network.Inspect, internal bool) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		if network.Internal != internal {
			return fmt.Errorf("Bad value for attribute 'internal': %t", network.Internal)
		}
		return nil
	}
}

func TestAccDockerNetwork_attachable(t *testing.T) {
	var n network.Inspect
	resourceName := "docker_network.foo"

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_network", "testAccDockerNetworkAttachableConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccNetwork(resourceName, &n),
					testAccNetworkAttachable(t, &n, true),
					resource.TestCheckResourceAttr(resourceName, "attachable", "true"),
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_network", "testAccDockerNetworkAttachableConfig"),
				PlanOnly: true,
			},
			{
				ResourceName:      resourceName,
				ImportState:       true,
				ImportStateVerify: true,
				// Podman does not report 'attachable', so it cannot be imported
				ImportStateVerifyIgnore: podmanNetworkImportIgnore(t, "attachable"),
			},
		},
	})
}

func testAccNetworkAttachable(t *testing.T, network *network.Inspect, attachable bool) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		// Podman ignores 'attachable': containers can always be attached to a network
		if testAccIsPodman(t) {
			return nil
		}
		if network.Attachable != attachable {
			return fmt.Errorf("Bad value for attribute 'attachable': %t", network.Attachable)
		}
		return nil
	}
}

func TestAccDockerNetwork_ingress(t *testing.T) {
	ctx := context.Background()
	var n network.Inspect

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			skipIfPodman(t, podmanNoSwarmReason)
			// as we join the swarm an ingress network is created by default
			// As only one can exist, we remove it for the test
			removeSwarmIngressNetwork(ctx, t)
		},
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_network", "testAccDockerNetworkIngressConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccNetwork("docker_network.foo", &n),
					testAccNetworkIngress(&n, true),
				),
			},
		},
		CheckDestroy: func(state *terraform.State) error {
			// we leave the swarm because in the next testAccPreCheck
			// the node will join the swarm again
			// and so recreate the default swarm ingress network
			return nodeLeaveSwarm(ctx, t)
		},
	})
}

func removeSwarmIngressNetwork(ctx context.Context, t *testing.T) {
	client, err := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
	if err != nil {
		t.Errorf("failed to create Docker client: %v", err)
	}
	networks, err := client.NetworkList(ctx, network.ListOptions{})
	if err != nil {
		t.Errorf("failed to list swarm networks: %v", err)
	}
	var ingressNetworkID string
	for _, network := range networks {
		if network.Ingress {
			ingressNetworkID = network.ID
			break
		}
	}
	err = client.NetworkRemove(ctx, ingressNetworkID)
	if err != nil {
		t.Errorf("failed to remove swarm ingress network '%s': %v", ingressNetworkID, err)
	}
}

func nodeLeaveSwarm(ctx context.Context, t *testing.T) error {
	client, err := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
	if err != nil {
		t.Errorf("failed to create Docker client: %v", err)
	}
	force := true
	err = client.SwarmLeave(ctx, force)
	if err != nil {
		t.Errorf("node failed to leave the swarm: %v", err)
	}
	return nil
}

func testAccNetworkIngress(network *network.Inspect, ingress bool) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		if network.Ingress != ingress {
			return fmt.Errorf("Bad value for attribute 'ingress': %t", network.Ingress)
		}
		return nil
	}
}

func TestAccDockerNetwork_ipv4(t *testing.T) {
	var n network.Inspect
	resourceName := "docker_network.foo"

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_network", "testAccDockerNetworkIPv4Config"),
				Check: resource.ComposeTestCheckFunc(
					testAccNetwork(resourceName, &n),
					testAccNetworkIPv4(&n, true),
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_network", "testAccDockerNetworkIPv4Config"),
				PlanOnly: true,
			},
			{
				ResourceName:      resourceName,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func testAccNetworkIPv4(network *network.Inspect, internal bool) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		if len(network.IPAM.Config) != 1 {
			return fmt.Errorf("Bad value for IPAM configuration count: %d", len(network.IPAM.Config))
		}
		if network.IPAM.Config[0].Subnet != "10.0.1.0/24" {
			return fmt.Errorf("Bad value for attribute 'subnet': %v", network.IPAM.Config[0].Subnet)
		}
		return nil
	}
}

func TestAccDockerNetwork_ipv6(t *testing.T) {
	t.Skip("TODO mavogel: need to fix ipv6 network state")
	var n network.Inspect
	resourceName := "docker_network.foo"

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_network", "testAccDockerNetworkIPv6Config"),
				Check: resource.ComposeTestCheckFunc(
					testAccNetwork(resourceName, &n),
					testAccNetworkIPv6(&n, true),
				),
			},
			// TODO mavogel: ipam config goes from 2->1
			// probably suppress diff -> #74 (import resources)
			{
				ResourceName:      resourceName,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func testAccNetworkIPv6(network *network.Inspect, internal bool) resource.TestCheckFunc { //nolint:unused
	return func(s *terraform.State) error {
		if !network.EnableIPv6 {
			return fmt.Errorf("Bad value for attribute 'ipv6': %t", network.EnableIPv6)
		}
		if len(network.IPAM.Config) != 2 {
			return fmt.Errorf("Bad value for IPAM configuration count: %d", len(network.IPAM.Config))
		}
		if network.IPAM.Config[1].Subnet != "fd00::1/64" {
			return fmt.Errorf("Bad value for attribute 'subnet': %v", network.IPAM.Config[1].Subnet)
		}
		return nil
	}
}

func TestAccDockerNetwork_labels(t *testing.T) {
	var n network.Inspect
	resourceName := "docker_network.foo"

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_network", "testAccDockerNetworkLabelsConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccNetwork(resourceName, &n),
					testCheckLabelMap(resourceName, "labels",
						map[string]string{
							"com.docker.compose.network": "foo",
							"com.docker.compose.project": "test",
						},
					),
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_network", "testAccDockerNetworkLabelsConfig"),
				PlanOnly: true,
			},
			{
				ResourceName:      resourceName,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// podmanNetworkImportIgnore returns the attributes to ignore when an imported network is
// verified on Podman, because Podman does not report them. On Docker nothing is ignored.
func podmanNetworkImportIgnore(t *testing.T, attributes ...string) []string {
	t.Helper()

	// without TF_ACC the test is skipped and no engine is available
	if os.Getenv(resource.EnvTfAcc) == "" || !testAccIsPodman(t) {
		return nil
	}

	return attributes
}

func TestAccDockerNetwork_noDrift(t *testing.T) {
	var n network.Inspect
	resourceName := "docker_network.foo"
	config := loadTestConfiguration(t, RESOURCE, "docker_network", "testAccDockerNetworkNoDriftConfig")

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					testAccNetwork(resourceName, &n),
					resource.TestCheckResourceAttr(resourceName, "driver", "bridge"),
					resource.TestCheckResourceAttr(resourceName, "scope", "local"),
					resource.TestCheckResourceAttr(resourceName, "internal", "true"),
					resource.TestCheckResourceAttr(resourceName, "ipam_driver", "default"),
					resource.TestCheckResourceAttr(resourceName, "ipam_options.%", "0"),
					resource.TestCheckResourceAttr(resourceName, "options.%", "1"),
					resource.TestCheckResourceAttr(resourceName, "options.com.docker.network.driver.mtu", "1400"),
					resource.TestCheckResourceAttr(resourceName, "ipam_config.#", "1"),
					resource.TestCheckTypeSetElemNestedAttrs(resourceName, "ipam_config.*", map[string]string{
						"subnet":            "10.0.20.0/24",
						"gateway":           "10.0.20.1",
						"ip_range":          "10.0.20.128/25",
						"aux_address.%":     "1",
						"aux_address.host1": "10.0.20.5",
					}),
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
			{
				ResourceName:      resourceName,
				ImportState:       true,
				ImportStateVerify: true,
				// Podman reports neither the Docker name of an option nor the IP range and the auxiliary addresses
				ImportStateVerifyIgnore: podmanNetworkImportIgnore(t, "options", "ipam_config"),
			},
		},
	})
}

func TestAccDockerNetwork_podmanGeneratedIPAM(t *testing.T) {
	var n network.Inspect
	config := loadTestConfiguration(t, RESOURCE, "docker_network", "testAccDockerNetworkPodmanGeneratedIPAMConfig")

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t); skipIfNotPodman(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					testAccNetwork("docker_network.dualstack", &n),
					resource.TestCheckResourceAttr("docker_network.dualstack", "ipv6", "true"),
					resource.TestCheckResourceAttr("docker_network.ipv6_subnet", "ipv6", "false"),
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
			{
				// the applied state of 'ipam_config' is the configured one, podman's answer is only read with a refresh
				RefreshState: true,
				Check: resource.ComposeTestCheckFunc(
					// podman generates the missing IPv6 subnet and the gateways
					resource.TestCheckResourceAttr("docker_network.dualstack", "ipv6", "true"),
					resource.TestCheckResourceAttr("docker_network.dualstack", "ipam_config.#", "2"),
					resource.TestCheckTypeSetElemNestedAttrs("docker_network.dualstack", "ipam_config.*", map[string]string{
						"subnet":  "10.0.21.0/24",
						"gateway": "10.0.21.1",
					}),
					// podman enables IPv6 on its own for an IPv6 subnet
					resource.TestCheckResourceAttr("docker_network.ipv6_subnet", "ipv6", "false"),
					resource.TestCheckResourceAttr("docker_network.ipv6_subnet", "ipam_config.#", "1"),
					resource.TestCheckTypeSetElemNestedAttrs("docker_network.ipv6_subnet", "ipam_config.*", map[string]string{
						"subnet":  "fd00:21::/64",
						"gateway": "fd00:21::1",
					}),
					// podman generates the subnet and reports its IPAM driver as an option
					resource.TestCheckResourceAttr("docker_network.generated", "ipam_config.#", "1"),
					resource.TestCheckResourceAttr("docker_network.generated", "ipam_options.%", "0"),
					resource.TestCheckResourceAttr("docker_network.generated", "options.%", "0"),
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
			{
				ResourceName:      "docker_network.dualstack",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// An imported network has the state podman reports: generated gateways and subnets and the
// podman names of the options. The configuration which created the network must still match.
func TestAccDockerNetwork_podmanImportNoDrift(t *testing.T) {
	ctx := context.Background()
	networkName := "tf-test-network-podman-import"
	config := fmt.Sprintf(`
		resource "docker_network" "foo" {
			name = "%s"
			ipv6 = true

			options = {
				"com.docker.network.driver.mtu" = "1400"
			}

			ipam_config {
				subnet = "10.0.22.0/24"
			}
		}
	`, networkName)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t); skipIfNotPodman(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					client, err := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
					if err != nil {
						t.Fatalf("failed to create Docker client: %v", err)
					}
					enableIPv6 := true
					_, err = client.NetworkCreate(ctx, networkName, network.CreateOptions{
						EnableIPv6: &enableIPv6,
						Options:    map[string]string{"com.docker.network.driver.mtu": "1400"},
						IPAM: &network.IPAM{
							Driver: "default",
							Config: []network.IPAMConfig{{Subnet: "10.0.22.0/24"}},
						},
					})
					if err != nil {
						t.Fatalf("failed to create the network to import: %v", err)
					}
				},
				Config:             config,
				ResourceName:       "docker_network.foo",
				ImportState:        true,
				ImportStateId:      networkName,
				ImportStatePersist: true,
			},
			{
				Config:   config,
				PlanOnly: true,
			},
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("docker_network.foo", "name", networkName),
					resource.TestCheckResourceAttr("docker_network.foo", "options.mtu", "1400"),
					resource.TestCheckResourceAttr("docker_network.foo", "ipam_config.#", "2"),
				),
			},
		},
	})
}
