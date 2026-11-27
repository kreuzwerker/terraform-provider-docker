package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func TestPodmanNetworkOptions(t *testing.T) {
	testCases := []struct {
		name       string
		configured map[string]interface{}
		reported   map[string]string
		expected   map[string]string
	}{
		{
			name:     "Should return the reported options if nothing is configured",
			reported: map[string]string{"mtu": "1400"},
			expected: map[string]string{"mtu": "1400"},
		},
		{
			name:       "Should keep the docker name of a translated option",
			configured: map[string]interface{}{"com.docker.network.driver.mtu": "1400"},
			reported:   map[string]string{"mtu": "1400"},
			expected:   map[string]string{"com.docker.network.driver.mtu": "1400"},
		},
		{
			name:       "Should keep the podman name of an option",
			configured: map[string]interface{}{"mtu": "1400"},
			reported:   map[string]string{"mtu": "1400"},
			expected:   map[string]string{"mtu": "1400"},
		},
		{
			name:       "Should report a changed value of a translated option with the podman name",
			configured: map[string]interface{}{"com.docker.network.driver.mtu": "1400"},
			reported:   map[string]string{"mtu": "1500"},
			expected:   map[string]string{"mtu": "1500"},
		},
		{
			name:       "Should report a removed translated option",
			configured: map[string]interface{}{"com.docker.network.driver.mtu": "1400"},
			reported:   map[string]string{},
			expected:   map[string]string{},
		},
		{
			name:       "Should keep configured options podman does not report",
			configured: map[string]interface{}{"com.docker.network.bridge.name": "br-test", "mtu": "1400"},
			reported:   map[string]string{"mtu": "1400"},
			expected:   map[string]string{"com.docker.network.bridge.name": "br-test", "mtu": "1400"},
		},
		{
			name:       "Should report options which are not configured",
			configured: map[string]interface{}{"mtu": "1400"},
			reported:   map[string]string{"mtu": "1400", "isolate": "true"},
			expected:   map[string]string{"mtu": "1400", "isolate": "true"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			actual := podmanNetworkOptions(tc.configured, tc.reported)
			if !reflect.DeepEqual(actual, tc.expected) {
				t.Fatalf("Expected options %#v, got %#v", tc.expected, actual)
			}
		})
	}
}

func TestPodmanIgnoredNetworkOptions(t *testing.T) {
	testCases := []struct {
		name       string
		configured map[string]interface{}
		driver     string
		reported   map[string]string
		expected   []string
	}{
		{
			name:     "Should return nothing if nothing is configured",
			driver:   "bridge",
			reported: map[string]string{},
			expected: []string{},
		},
		{
			name:       "Should not return options podman reports",
			configured: map[string]interface{}{"com.docker.network.driver.mtu": "1400", "mode": "bridge"},
			driver:     "macvlan",
			reported:   map[string]string{"mtu": "1400", "mode": "bridge"},
			expected:   []string{},
		},
		{
			name:       "Should not return the interface options of the driver",
			configured: map[string]interface{}{"com.docker.network.bridge.name": "br-test"},
			driver:     "bridge",
			reported:   map[string]string{},
			expected:   []string{},
		},
		{
			name:       "Should not return the parent of a macvlan network",
			configured: map[string]interface{}{"parent": "eth0"},
			driver:     "macvlan",
			reported:   map[string]string{},
			expected:   []string{},
		},
		{
			name:       "Should return the interface options of another driver",
			configured: map[string]interface{}{"com.docker.network.bridge.name": "br-test", "parent": "eth0", "mode": "bridge"},
			driver:     "bridge",
			reported:   map[string]string{},
			expected:   []string{"mode", "parent"},
		},
		{
			name:       "Should return every option podman does not know",
			configured: map[string]interface{}{"mtu": "1400", "isolate": "strict", "vlan": "7", "com.docker.network.bridge.enable_icc": "false"},
			driver:     "bridge",
			reported:   map[string]string{"mtu": "1400"},
			expected:   []string{"com.docker.network.bridge.enable_icc", "isolate", "vlan"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			actual := podmanIgnoredNetworkOptions(tc.configured, tc.driver, tc.reported)
			if !reflect.DeepEqual(actual, tc.expected) {
				t.Fatalf("Expected ignored options %#v, got %#v", tc.expected, actual)
			}
		})
	}
}

func TestPodmanNetworkCreateWarnings(t *testing.T) {
	testCases := []struct {
		name            string
		config          map[string]interface{}
		ignoredOptions  []string
		createWarning   string
		expectedDetails []string
	}{
		{
			name:   "Should not warn about a network podman supports",
			config: map[string]interface{}{"name": "foo", "options": map[string]interface{}{"mtu": "1400"}},
		},
		{
			name:            "Should name every ignored option instead of the one podman warns about",
			config:          map[string]interface{}{"name": "foo", "attachable": true, "options": map[string]interface{}{"isolate": "strict", "vlan": "7"}},
			ignoredOptions:  []string{"isolate", "vlan"},
			createWarning:   `"vlan: 7" is not a recognized option`,
			expectedDetails: []string{`Podman does not support the following settings of the network 'foo' and ignores them: attachable, options["isolate"], options["vlan"]`},
		},
		{
			name:            "Should keep other warnings of podman",
			config:          map[string]interface{}{"name": "foo", "options": map[string]interface{}{"parent": "eth0"}},
			ignoredOptions:  []string{"parent"},
			createWarning:   "something else happened",
			expectedDetails: []string{`Podman does not support the following settings of the network 'foo' and ignores them: options["parent"]`, "something else happened"},
		},
		{
			name:            "Should keep the warning of podman if the ignored options are unknown",
			config:          map[string]interface{}{"name": "foo", "options": map[string]interface{}{"vlan": "7"}},
			createWarning:   `"vlan: 7" is not a recognized option`,
			expectedDetails: []string{`"vlan: 7" is not a recognized option`},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			d := schema.TestResourceDataRaw(t, resourceDockerNetwork().Schema, tc.config)

			diags := podmanNetworkCreateWarnings(d, tc.ignoredOptions, tc.createWarning)
			if len(diags) != len(tc.expectedDetails) {
				t.Fatalf("Expected %d warnings, got %#v", len(tc.expectedDetails), diags)
			}
			for i, expectedDetail := range tc.expectedDetails {
				if diags[i].Severity != diag.Warning {
					t.Fatalf("Expected a warning, got %#v", diags[i])
				}
				if diags[i].Detail != expectedDetail {
					t.Fatalf("Expected the warning '%s', got '%s'", expectedDetail, diags[i].Detail)
				}
			}
		})
	}
}

func TestPodmanNetworkOptionsEquivalent(t *testing.T) {
	testCases := []struct {
		name       string
		configured map[string]interface{}
		state      map[string]interface{}
		expected   bool
	}{
		{
			name:       "Should match the docker and the podman name of an option",
			configured: map[string]interface{}{"com.docker.network.driver.mtu": "1400"},
			state:      map[string]interface{}{"mtu": "1400"},
			expected:   true,
		},
		{
			name:       "Should not match different values",
			configured: map[string]interface{}{"com.docker.network.driver.mtu": "1400"},
			state:      map[string]interface{}{"mtu": "1500"},
		},
		{
			name:       "Should not match an option which is missing in the state",
			configured: map[string]interface{}{"mtu": "1400", "isolate": "true"},
			state:      map[string]interface{}{"mtu": "1400"},
		},
		{
			name:       "Should not match an option which is not configured",
			configured: map[string]interface{}{"mtu": "1400"},
			state:      map[string]interface{}{"mtu": "1400", "isolate": "true"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if actual := podmanNetworkOptionsEquivalent(tc.configured, tc.state); actual != tc.expected {
				t.Fatalf("Expected equivalence to be %t, got %t", tc.expected, actual)
			}
		})
	}
}

func TestPodmanIPAMConfigs(t *testing.T) {
	configured := []network.IPAMConfig{
		{Subnet: "10.0.1.0/24", IPRange: "10.0.1.128/25", AuxAddress: map[string]string{"host1": "10.0.1.5"}},
	}
	reported := []network.IPAMConfig{
		{Subnet: "fd00:1::/64", Gateway: "fd00:1::1"},
		{Subnet: "10.0.1.0/24", Gateway: "10.0.1.1"},
	}
	expected := []network.IPAMConfig{
		{Subnet: "fd00:1::/64", Gateway: "fd00:1::1"},
		{Subnet: "10.0.1.0/24", Gateway: "10.0.1.1", IPRange: "10.0.1.128/25", AuxAddress: map[string]string{"host1": "10.0.1.5"}},
	}

	actual := podmanIPAMConfigs(configured, reported)
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("Expected IPAM configs %#v, got %#v", expected, actual)
	}

	if actual := podmanIPAMConfigs(nil, reported); !reflect.DeepEqual(actual, reported) {
		t.Fatalf("Expected the reported IPAM configs %#v if nothing is configured, got %#v", reported, actual)
	}

	// a subnet without a gateway, e.g. of an internal network of the CNI backend
	withoutGateway := []network.IPAMConfig{{Subnet: "10.0.1.0/24", Gateway: "<nil>"}}
	expectedWithoutGateway := []network.IPAMConfig{{Subnet: "10.0.1.0/24"}}
	if actual := podmanIPAMConfigs([]network.IPAMConfig{{Subnet: "10.0.1.0/24"}}, withoutGateway); !reflect.DeepEqual(actual, expectedWithoutGateway) {
		t.Fatalf("Expected the IPAM configs %#v for a subnet without a gateway, got %#v", expectedWithoutGateway, actual)
	}
}

func TestPodmanIPAMConfigsEquivalent(t *testing.T) {
	testCases := []struct {
		name       string
		configured []network.IPAMConfig
		state      []network.IPAMConfig
		expected   bool
	}{
		{
			name:       "Should match a subnet with a generated gateway",
			configured: []network.IPAMConfig{{Subnet: "10.0.1.0/24"}},
			state:      []network.IPAMConfig{{Subnet: "10.0.1.0/24", Gateway: "10.0.1.1"}},
			expected:   true,
		},
		{
			name:       "Should match a subnet with the configured gateway",
			configured: []network.IPAMConfig{{Subnet: "10.0.1.0/24", Gateway: "10.0.1.254"}},
			state:      []network.IPAMConfig{{Subnet: "10.0.1.0/24", Gateway: "10.0.1.254"}},
			expected:   true,
		},
		{
			name:       "Should match subnets and gateways in a different spelling",
			configured: []network.IPAMConfig{{Subnet: "fd00:0:0:1::/64", Gateway: "fd00:0:0:1::1"}},
			state:      []network.IPAMConfig{{Subnet: "fd00:0:0:1::/64", Gateway: "fd00:0:0:1:0:0:0:1"}, {Subnet: "10.89.0.0/24", Gateway: "10.89.0.1"}},
			expected:   true,
		},
		{
			name:       "Should match a generated subnet of an address family which is not configured",
			configured: []network.IPAMConfig{{Subnet: "10.0.1.0/24"}},
			state:      []network.IPAMConfig{{Subnet: "10.0.1.0/24", Gateway: "10.0.1.1"}, {Subnet: "fd28:fa15:a43d:7b01::/64", Gateway: "fd28:fa15:a43d:7b01::1"}},
			expected:   true,
		},
		{
			name:       "Should match a generated IPv6 gateway",
			configured: []network.IPAMConfig{{Subnet: "fd00:1::/64"}},
			state:      []network.IPAMConfig{{Subnet: "fd00:1::/64", Gateway: "fd00:1::1"}},
			expected:   true,
		},
		{
			name:       "Should match a subnet without a gateway",
			configured: []network.IPAMConfig{{Subnet: "10.0.1.0/24"}},
			state:      []network.IPAMConfig{{Subnet: "10.0.1.0/24"}},
			expected:   true,
		},
		{
			name:       "Should not match a gateway which is not configured any more",
			configured: []network.IPAMConfig{{Subnet: "10.0.1.0/24"}},
			state:      []network.IPAMConfig{{Subnet: "10.0.1.0/24", Gateway: "10.0.1.254"}},
		},
		{
			name:       "Should not match an IPv6 gateway which is not configured any more",
			configured: []network.IPAMConfig{{Subnet: "fd00:1::/64"}},
			state:      []network.IPAMConfig{{Subnet: "fd00:1::/64", Gateway: "fd00:1::fe"}},
		},
		{
			name:       "Should not match a different gateway",
			configured: []network.IPAMConfig{{Subnet: "10.0.1.0/24", Gateway: "10.0.1.254"}},
			state:      []network.IPAMConfig{{Subnet: "10.0.1.0/24", Gateway: "10.0.1.1"}},
		},
		{
			name:       "Should not match a different subnet",
			configured: []network.IPAMConfig{{Subnet: "10.0.2.0/24"}},
			state:      []network.IPAMConfig{{Subnet: "10.0.1.0/24", Gateway: "10.0.1.1"}},
		},
		{
			name:       "Should not match an additional subnet of a configured address family",
			configured: []network.IPAMConfig{{Subnet: "10.0.1.0/24"}},
			state:      []network.IPAMConfig{{Subnet: "10.0.1.0/24", Gateway: "10.0.1.1"}, {Subnet: "10.0.2.0/24", Gateway: "10.0.2.1"}},
		},
		{
			name:       "Should not match a removed subnet",
			configured: []network.IPAMConfig{{Subnet: "10.0.1.0/24"}, {Subnet: "10.0.2.0/24"}},
			state:      []network.IPAMConfig{{Subnet: "10.0.1.0/24", Gateway: "10.0.1.1"}},
		},
		{
			name:       "Should not match an ip range which is missing in the state",
			configured: []network.IPAMConfig{{Subnet: "10.0.1.0/24", IPRange: "10.0.1.128/25"}},
			state:      []network.IPAMConfig{{Subnet: "10.0.1.0/24", Gateway: "10.0.1.1"}},
		},
		{
			name:       "Should not match different auxiliary addresses",
			configured: []network.IPAMConfig{{Subnet: "10.0.1.0/24", AuxAddress: map[string]string{"host1": "10.0.1.5"}}},
			state:      []network.IPAMConfig{{Subnet: "10.0.1.0/24", Gateway: "10.0.1.1", AuxAddress: map[string]string{"host1": "10.0.1.6"}}},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if actual := podmanIPAMConfigsEquivalent(tc.configured, tc.state); actual != tc.expected {
				t.Fatalf("Expected equivalence to be %t, got %t", tc.expected, actual)
			}
		})
	}
}

func TestResourceDockerNetworkCustomizeDiff(t *testing.T) {
	// the state podman reports for a network: generated gateway and the podman name of the mtu option
	stateIPAMConfigs := []network.IPAMConfig{
		{Subnet: "10.0.20.0/24", Gateway: "10.0.20.1", IPRange: "10.0.20.128/25", AuxAddress: map[string]string{"host1": "10.0.20.5"}},
	}
	stateOptions := map[string]string{"mtu": "1400"}
	equivalentConfig := map[string]interface{}{
		"name":    "foo",
		"options": map[string]interface{}{"com.docker.network.driver.mtu": "1400"},
		"ipam_config": []interface{}{map[string]interface{}{
			"subnet":      "10.0.20.0/24",
			"ip_range":    "10.0.20.128/25",
			"aux_address": map[string]interface{}{"host1": "10.0.20.5"},
		}},
	}

	testCases := []struct {
		name                string
		newEngine           func(t *testing.T) *fakeEngine
		config              map[string]interface{}
		expectedRequiresNew bool
	}{
		{
			name:      "Should not replace a podman network if the config describes the state",
			newEngine: newFakePodmanEngine,
			config:    equivalentConfig,
		},
		{
			name:      "Should replace a podman network if the subnet changes",
			newEngine: newFakePodmanEngine,
			config: map[string]interface{}{
				"name":        "foo",
				"options":     map[string]interface{}{"mtu": "1400"},
				"ipam_config": []interface{}{map[string]interface{}{"subnet": "10.0.30.0/24"}},
			},
			expectedRequiresNew: true,
		},
		{
			name:      "Should replace a podman network if an option changes",
			newEngine: newFakePodmanEngine,
			config: map[string]interface{}{
				"name":    "foo",
				"options": map[string]interface{}{"com.docker.network.driver.mtu": "1500"},
				"ipam_config": []interface{}{map[string]interface{}{
					"subnet":      "10.0.20.0/24",
					"ip_range":    "10.0.20.128/25",
					"aux_address": map[string]interface{}{"host1": "10.0.20.5"},
				}},
			},
			expectedRequiresNew: true,
		},
		{
			name:                "Should not change the diff for docker",
			newEngine:           newFakeDockerEngine,
			config:              equivalentConfig,
			expectedRequiresNew: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			networkResource := resourceDockerNetwork()
			d := networkResource.TestResourceData()
			d.SetId("0123456789ab")
			d.Set("name", "foo")
			d.Set("driver", "bridge")
			d.Set("internal", false)
			d.Set("ipam_driver", "default")
			d.Set("scope", "local")
			d.Set("options", stateOptions)
			if err := d.Set("ipam_config", flattenIpamConfigSpec(stateIPAMConfigs)); err != nil {
				t.Fatalf("failed to set ipam_config: %s", err)
			}

			meta := tc.newEngine(t).providerConfig(false)
			diff, err := networkResource.Diff(context.Background(), d.State(), terraform.NewResourceConfigRaw(tc.config), meta)
			if err != nil {
				t.Fatalf("failed to diff the network: %s", err)
			}

			if tc.expectedRequiresNew {
				if diff == nil || !diff.RequiresNew() {
					t.Fatalf("Expected the network to be replaced, got the diff: %v", diff)
				}
				return
			}
			if diff != nil && len(diff.Attributes) > 0 {
				t.Fatalf("Expected no diff, got: %v", diff)
			}
		})
	}
}

func TestPodmanVolumeDriverOpts(t *testing.T) {
	testCases := []struct {
		name       string
		configured map[string]interface{}
		reported   map[string]string
		expected   map[string]string
	}{
		{
			name: "Should return nil options",
		},
		{
			name:     "Should keep options without mount options",
			reported: map[string]string{"type": "btrfs", "device": "/dev/sda2"},
			expected: map[string]string{"type": "btrfs", "device": "/dev/sda2"},
		},
		{
			name:       "Should remove the options podman derives from the mount options",
			configured: map[string]interface{}{"type": "tmpfs", "device": "tmpfs", "o": "size=10m,uid=1000,gid=1001,nodev"},
			reported:   map[string]string{"type": "tmpfs", "device": "tmpfs", "o": "size=10m,uid=1000,gid=1001,nodev", "SIZE": "10m", "UID": "1000", "GID": "1001"},
			expected:   map[string]string{"type": "tmpfs", "device": "tmpfs", "o": "size=10m,uid=1000,gid=1001,nodev"},
		},
		{
			name:     "Should remove the derived options if nothing is configured",
			reported: map[string]string{"o": "uid=1000", "UID": "1000"},
			expected: map[string]string{"o": "uid=1000"},
		},
		{
			name:       "Should keep upper case options which are not derived from the mount options",
			configured: map[string]interface{}{"o": "size=10m,nodev"},
			reported:   map[string]string{"o": "size=10m,nodev", "SIZE": "20m", "UID": "1000"},
			expected:   map[string]string{"o": "size=10m,nodev", "SIZE": "20m", "UID": "1000"},
		},
		{
			name:       "Should restore noquota as the only mount option",
			configured: map[string]interface{}{"o": "noquota"},
			reported:   map[string]string{"NOQUOTA": "true"},
			expected:   map[string]string{"o": "noquota"},
		},
		{
			name:       "Should restore noquota at the configured position of the mount options",
			configured: map[string]interface{}{"o": "noquota,uid=1000,nodev"},
			reported:   map[string]string{"o": "uid=1000,nodev", "UID": "1000", "NOQUOTA": "true"},
			expected:   map[string]string{"o": "noquota,uid=1000,nodev"},
		},
		{
			name:     "Should restore noquota at the end of the mount options if nothing is configured",
			reported: map[string]string{"o": "uid=1000", "UID": "1000", "NOQUOTA": "true"},
			expected: map[string]string{"o": "uid=1000,noquota"},
		},
		{
			name:       "Should not add noquota to the mount options twice",
			configured: map[string]interface{}{"o": "uid=1000,noquota"},
			reported:   map[string]string{"o": "uid=1000,noquota", "UID": "1000", "NOQUOTA": "true"},
			expected:   map[string]string{"o": "uid=1000,noquota"},
		},
		{
			name:       "Should report changed mount options",
			configured: map[string]interface{}{"o": "uid=1000,noquota"},
			reported:   map[string]string{"o": "uid=1001", "UID": "1001"},
			expected:   map[string]string{"o": "uid=1001"},
		},
		{
			name:       "Should keep derived options which are configured as such",
			configured: map[string]interface{}{"NOQUOTA": "true", "UID": "1000", "o": "uid=1000"},
			reported:   map[string]string{"NOQUOTA": "true", "UID": "1000", "o": "uid=1000"},
			expected:   map[string]string{"NOQUOTA": "true", "UID": "1000", "o": "uid=1000"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			actual := podmanVolumeDriverOpts(tc.configured, tc.reported)
			if !reflect.DeepEqual(actual, tc.expected) {
				t.Fatalf("Expected driver options %#v, got %#v", tc.expected, actual)
			}
		})
	}
}

// newFakeRemoveEngine mimics an engine which answers every DELETE request with the given error.
func newFakeRemoveEngine(t *testing.T, status int, body string) *client.Client {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodDelete {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(server.Close)

	dockerClient, err := client.NewClientWithOpts(
		client.WithHost("tcp://"+strings.TrimPrefix(server.URL, "http://")),
		client.WithVersion("1.41"),
	)
	if err != nil {
		t.Fatalf("failed to create the client: %s", err)
	}
	t.Cleanup(func() { _ = dockerClient.Close() })

	return dockerClient
}

func TestRemoveRefreshFuncsWaitWhileInUse(t *testing.T) {
	testCases := []struct {
		name   string
		status int
		body   string
	}{
		{
			name:   "docker network",
			status: http.StatusForbidden,
			body:   `{"message":"error while removing network: network foo id 0123 has active endpoints"}`,
		},
		{
			name:   "podman network",
			status: http.StatusInternalServerError,
			body:   `{"cause":"network is being used","message":"\"foo\" has associated containers with it. Use -f to forcibly delete containers and pods: network is being used","response":500}`,
		},
		{
			name:   "docker volume",
			status: http.StatusConflict,
			body:   `{"message":"remove foo: volume is in use - [0123]"}`,
		},
		{
			name:   "podman volume",
			status: http.StatusConflict,
			body:   `{"cause":"volume is being used","message":"volume foo is being used by the following container(s): 0123: volume is being used","response":409}`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			dockerClient := newFakeRemoveEngine(t, tc.status, tc.body)

			var state string
			var err error
			if strings.HasSuffix(tc.name, "network") {
				d := resourceDockerNetwork().TestResourceData()
				d.SetId("foo")
				_, state, err = resourceDockerNetworkRemoveRefreshFunc(ctx, d, nil, dockerClient)()
				if state != "pending" {
					t.Fatalf("Expected the state 'pending', got '%s'", state)
				}
			} else {
				_, state, err = resourceDockerVolumeRemoveRefreshFunc("foo", nil, dockerClient)()
				if state != "in_use" {
					t.Fatalf("Expected the state 'in_use', got '%s'", state)
				}
			}
			if err != nil {
				t.Fatalf("Expected no error while the resource is in use, got: %s", err)
			}
		})
	}
}
