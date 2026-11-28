package provider

import (
	"reflect"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

func TestVolumeSetToDockerVolumes_withSELinuxRelabelModes(t *testing.T) {
	volumeResource := resourceDockerContainer().Schema["volumes"].Elem.(*schema.Resource)
	hash := schema.HashResource(volumeResource)

	testCases := []struct {
		name     string
		readOnly bool
		relabel  string
		expected string
	}{
		{
			name:     "without_relabel",
			readOnly: false,
			relabel:  "",
			expected: "/host/path:/container/path:rw",
		},
		{
			name:     "shared_relabel",
			readOnly: true,
			relabel:  "z",
			expected: "/host/path:/container/path:ro,z",
		},
		{
			name:     "private_relabel",
			readOnly: false,
			relabel:  "Z",
			expected: "/host/path:/container/path:rw,Z",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			volumes := schema.NewSet(hash, []interface{}{
				map[string]interface{}{
					"from_container":  "",
					"container_path":  "/container/path",
					"host_path":       "/host/path",
					"volume_name":     "",
					"read_only":       tc.readOnly,
					"selinux_relabel": tc.relabel,
				},
			})

			_, binds, volumesFrom, err := volumeSetToDockerVolumes(volumes)
			if err != nil {
				t.Fatalf("unexpected error: %s", err)
			}
			if len(volumesFrom) != 0 {
				t.Fatalf("expected no volumes_from entries, got %d", len(volumesFrom))
			}
			if len(binds) != 1 {
				t.Fatalf("expected one bind entry, got %d", len(binds))
			}
			if binds[0] != tc.expected {
				t.Fatalf("expected bind %q, got %q", tc.expected, binds[0])
			}
		})
	}
}

func TestVolumeSetToDockerVolumes_HostPathPrecedence(t *testing.T) {
	volumeResource := resourceDockerContainer().Schema["volumes"].Elem.(*schema.Resource)
	hash := schema.HashResource(volumeResource)

	volumes := schema.NewSet(hash, []interface{}{
		map[string]interface{}{
			"from_container":  "",
			"container_path":  "/container/path",
			"host_path":       "/host/path",
			"volume_name":     "named-volume",
			"read_only":       false,
			"selinux_relabel": "",
		},
	})

	_, binds, volumesFrom, err := volumeSetToDockerVolumes(volumes)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if len(volumesFrom) != 0 {
		t.Fatalf("expected no volumes_from entries, got %d", len(volumesFrom))
	}
	if len(binds) != 1 {
		t.Fatalf("expected one bind entry, got %d", len(binds))
	}
	if binds[0] != "/host/path:/container/path:rw" {
		t.Fatalf("expected host_path bind to be used, got %q", binds[0])
	}
}

func TestFlattenExtraHosts(t *testing.T) {
	got := flattenExtraHosts([]string{"testhost:10.0.1.0", "testhost6:fd00::7", "gateway:host-gateway", "broken"})
	want := []interface{}{
		map[string]interface{}{"host": "testhost", "ip": "10.0.1.0"},
		map[string]interface{}{"host": "testhost6", "ip": "fd00::7"},
		map[string]interface{}{"host": "gateway", "ip": "host-gateway"},
		map[string]interface{}{"host": "broken", "ip": ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expected the extra hosts %#v, got %#v", want, got)
	}
}

func TestContainerLogOptsForState(t *testing.T) {
	containerLogOpts := map[string]string{
		"max-size": "100m",
		"max-file": "3",
	}

	testCases := []struct {
		name        string
		rawConfig   map[string]interface{}
		wantLogOpts map[string]string
	}{
		{
			name:        "log_opts omitted from configuration",
			rawConfig:   map[string]interface{}{},
			wantLogOpts: nil,
		},
		{
			name: "log_opts configured",
			rawConfig: map[string]interface{}{
				"log_opts": map[string]interface{}{
					"max-size": "100m",
					"max-file": "3",
				},
			},
			wantLogOpts: containerLogOpts,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			resourceData := schema.TestResourceDataRaw(t, resourceDockerContainer().Schema, tc.rawConfig)
			got := containerLogOptsForState(resourceData, containerLogOpts)

			if !reflect.DeepEqual(tc.wantLogOpts, got) {
				t.Fatalf("expected log opts %#v, got %#v", tc.wantLogOpts, got)
			}
		})
	}
}

func testContainerPort(internal int, external int, ip string, protocol string) interface{} {
	return map[string]interface{}{"internal": internal, "external": external, "ip": ip, "protocol": protocol}
}

func TestContainerPortsEquivalent(t *testing.T) {
	tests := []struct {
		name     string
		oldPorts []interface{}
		newPorts []interface{}
		want     bool
	}{
		{name: "no ports", want: true},
		{
			name:     "the same order",
			oldPorts: []interface{}{testContainerPort(80, 8080, "0.0.0.0", "tcp"), testContainerPort(81, 8081, "0.0.0.0", "tcp")},
			newPorts: []interface{}{testContainerPort(80, 8080, "0.0.0.0", "tcp"), testContainerPort(81, 8081, "0.0.0.0", "tcp")},
			want:     true,
		},
		{
			name:     "another order",
			oldPorts: []interface{}{testContainerPort(80, 8080, "0.0.0.0", "tcp"), testContainerPort(81, 8081, "0.0.0.0", "tcp")},
			newPorts: []interface{}{testContainerPort(81, 8081, "0.0.0.0", "tcp"), testContainerPort(80, 8080, "0.0.0.0", "tcp")},
			want:     true,
		},
		{
			name:     "a container port published twice in another order",
			oldPorts: []interface{}{testContainerPort(80, 8080, "0.0.0.0", "tcp"), testContainerPort(80, 8081, "127.0.0.1", "tcp"), testContainerPort(81, 8082, "0.0.0.0", "tcp")},
			newPorts: []interface{}{testContainerPort(81, 8082, "0.0.0.0", "tcp"), testContainerPort(80, 8081, "127.0.0.1", "tcp"), testContainerPort(80, 8080, "0.0.0.0", "tcp")},
			want:     true,
		},
		{
			name:     "tcp and udp of one port in another order",
			oldPorts: []interface{}{testContainerPort(80, 8080, "0.0.0.0", "tcp"), testContainerPort(80, 8080, "0.0.0.0", "udp")},
			newPorts: []interface{}{testContainerPort(80, 8080, "0.0.0.0", "udp"), testContainerPort(80, 8080, "0.0.0.0", "tcp")},
			want:     true,
		},
		{
			name:     "a host port left to the engine",
			oldPorts: []interface{}{testContainerPort(80, 32768, "0.0.0.0", "tcp"), testContainerPort(81, 8081, "0.0.0.0", "tcp")},
			newPorts: []interface{}{testContainerPort(81, 8081, "0.0.0.0", "tcp"), testContainerPort(80, 0, "0.0.0.0", "tcp")},
			want:     true,
		},
		{
			name:     "a host port left to the engine next to a fixed one of the same container port",
			oldPorts: []interface{}{testContainerPort(80, 8080, "0.0.0.0", "tcp"), testContainerPort(80, 32768, "0.0.0.0", "tcp")},
			newPorts: []interface{}{testContainerPort(80, 0, "0.0.0.0", "tcp"), testContainerPort(80, 8080, "0.0.0.0", "tcp")},
			want:     true,
		},
		{
			name:     "another host port",
			oldPorts: []interface{}{testContainerPort(80, 8080, "0.0.0.0", "tcp")},
			newPorts: []interface{}{testContainerPort(80, 8081, "0.0.0.0", "tcp")},
		},
		{
			name:     "another host address",
			oldPorts: []interface{}{testContainerPort(80, 8080, "0.0.0.0", "tcp")},
			newPorts: []interface{}{testContainerPort(80, 8080, "127.0.0.1", "tcp")},
		},
		{
			name:     "another protocol",
			oldPorts: []interface{}{testContainerPort(80, 8080, "0.0.0.0", "tcp")},
			newPorts: []interface{}{testContainerPort(80, 8080, "0.0.0.0", "udp")},
		},
		{
			name:     "another container port",
			oldPorts: []interface{}{testContainerPort(80, 8080, "0.0.0.0", "tcp")},
			newPorts: []interface{}{testContainerPort(81, 8080, "0.0.0.0", "tcp")},
		},
		{
			name:     "a port twice instead of two ports",
			oldPorts: []interface{}{testContainerPort(80, 8080, "0.0.0.0", "tcp"), testContainerPort(81, 8081, "0.0.0.0", "tcp")},
			newPorts: []interface{}{testContainerPort(80, 8080, "0.0.0.0", "tcp"), testContainerPort(80, 8080, "0.0.0.0", "tcp")},
		},
		{
			name:     "a removed port",
			oldPorts: []interface{}{testContainerPort(80, 8080, "0.0.0.0", "tcp"), testContainerPort(81, 8081, "0.0.0.0", "tcp")},
			newPorts: []interface{}{testContainerPort(80, 8080, "0.0.0.0", "tcp")},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := containerPortsEquivalent(test.oldPorts, test.newPorts); got != test.want {
				t.Fatalf("expected %t, got %t", test.want, got)
			}
		})
	}
}

func TestFlattenDevices(t *testing.T) {
	singleDeviceMappings := []container.DeviceMapping{
		{
			PathOnHost:        "/dev/test0",
			PathInContainer:   "/dev/container0",
			CgroupPermissions: "rwm",
		},
	}

	t.Run("does not panic when configured devices are empty", func(t *testing.T) {
		got := flattenDevices(singleDeviceMappings, schema.NewSet(schema.HashString, []interface{}{}))
		if len(got) != 1 {
			t.Fatalf("expected 1 device, got %d", len(got))
		}

		deviceMap := got[0].(map[string]interface{})
		if _, ok := deviceMap["container_path"]; ok {
			t.Fatalf("expected container_path to be omitted when not explicitly configured")
		}
	})

	t.Run("keeps container_path when explicitly configured", func(t *testing.T) {
		deviceResource := resourceDockerContainer().Schema["devices"].Elem.(*schema.Resource)
		hash := schema.HashResource(deviceResource)
		configuredDevices := schema.NewSet(hash, []interface{}{
			map[string]interface{}{
				"host_path":      "/dev/test0",
				"container_path": "/dev/container0",
				"permissions":    "rwm",
			},
		})

		got := flattenDevices(singleDeviceMappings, configuredDevices)
		if len(got) != 1 {
			t.Fatalf("expected 1 device, got %d", len(got))
		}

		deviceMap := got[0].(map[string]interface{})
		if deviceMap["container_path"] != "/dev/container0" {
			t.Fatalf("expected container_path to be preserved, got %#v", deviceMap["container_path"])
		}
	})

	t.Run("matches configured devices by host_path instead of index", func(t *testing.T) {
		deviceMappings := []container.DeviceMapping{
			{
				PathOnHost:        "/dev/test0",
				PathInContainer:   "/dev/container0",
				CgroupPermissions: "rwm",
			},
			{
				PathOnHost:        "/dev/test1",
				PathInContainer:   "/dev/container1",
				CgroupPermissions: "rwm",
			},
		}

		deviceResource := resourceDockerContainer().Schema["devices"].Elem.(*schema.Resource)
		hash := schema.HashResource(deviceResource)
		configuredDevices := schema.NewSet(hash, []interface{}{
			map[string]interface{}{
				"host_path":      "/dev/test1",
				"container_path": "/dev/container1",
				"permissions":    "rwm",
			},
		})

		got := flattenDevices(deviceMappings, configuredDevices)

		first := got[0].(map[string]interface{})
		if _, ok := first["container_path"]; ok {
			t.Fatalf("expected first device to omit container_path when not configured")
		}

		second := got[1].(map[string]interface{})
		if second["container_path"] != "/dev/container1" {
			t.Fatalf("expected second device container_path to be preserved, got %#v", second["container_path"])
		}
	})
}

func TestConfiguredContainerPorts(t *testing.T) {
	configured := []interface{}{testContainerPort(8080, 18080, "0.0.0.0", "tcp"), testContainerPort(53, 0, "0.0.0.0", "udp")}
	reported := []interface{}{
		testContainerPort(53, 32769, "0.0.0.0", "tcp"),
		testContainerPort(53, 32770, "0.0.0.0", "udp"),
		testContainerPort(8080, 18080, "0.0.0.0", "tcp"),
		testContainerPort(8081, 32768, "0.0.0.0", "udp"),
	}
	want := []interface{}{testContainerPort(53, 32770, "0.0.0.0", "udp"), testContainerPort(8080, 18080, "0.0.0.0", "tcp")}
	if got := configuredContainerPorts(configured, reported); !reflect.DeepEqual(got, want) {
		t.Fatalf("expected the configured ports %#v, got %#v", want, got)
	}
	if got := configuredContainerPorts(nil, reported); len(got) != 0 {
		t.Fatalf("expected no ports without configured ports, got %#v", got)
	}
}

func TestDeviceCgroupRulesSchemaAndConversion(t *testing.T) {
	schemaField, ok := resourceDockerContainer().Schema["device_cgroup_rules"]
	if !ok {
		t.Fatalf("expected device_cgroup_rules to be present in schema")
	}
	if schemaField.Type != schema.TypeSet {
		t.Fatalf("expected device_cgroup_rules to be a set, got %v", schemaField.Type)
	}
	if elem, ok := schemaField.Elem.(*schema.Schema); !ok || elem.Type != schema.TypeString {
		t.Fatalf("expected device_cgroup_rules elements to be strings")
	}

	resourceData := schema.TestResourceDataRaw(t, resourceDockerContainer().Schema, map[string]interface{}{
		"device_cgroup_rules": []interface{}{"c 189:* rmw"},
	})
	value := resourceData.Get("device_cgroup_rules").(*schema.Set)

	got := stringSetToStringSlice(value)
	if !reflect.DeepEqual(got, []string{"c 189:* rmw"}) {
		t.Fatalf("unexpected device_cgroup_rules conversion: %#v", got)
	}

	if flattened := flattenDeviceCgroupRules([]string{"c 189:* rmw"}); !reflect.DeepEqual(flattened, []interface{}{"c 189:* rmw"}) {
		t.Fatalf("unexpected device_cgroup_rules flattening: %#v", flattened)
	}
}

func TestFlattenContainerNetworks(t *testing.T) {
	if got := flattenContainerNetworks(nil); len(got) != 0 {
		t.Fatalf("expected no networks without network settings, got %#v", got)
	}

	settings := &container.NetworkSettings{Networks: map[string]*network.EndpointSettings{
		"tftest-c": {IPAddress: "10.0.3.2", IPPrefixLen: 24, Gateway: "10.0.3.1", MacAddress: "02:42:0a:00:03:02"},
		"tftest-a": {IPAddress: "10.0.1.2", IPPrefixLen: 24, Gateway: "10.0.1.1", GlobalIPv6Address: "fd00:1::2", GlobalIPv6PrefixLen: 64, IPv6Gateway: "fd00:1::1"},
		"tftest-d": nil,
		"tftest-b": {IPAddress: "10.0.2.2", IPPrefixLen: 16, Gateway: "10.0.2.1"},
	}}
	want := []interface{}{
		map[string]interface{}{
			"network_name": "tftest-a", "ip_address": "10.0.1.2", "ip_prefix_length": 24, "gateway": "10.0.1.1",
			"global_ipv6_address": "fd00:1::2", "global_ipv6_prefix_length": 64, "ipv6_gateway": "fd00:1::1", "mac_address": "",
		},
		map[string]interface{}{
			"network_name": "tftest-b", "ip_address": "10.0.2.2", "ip_prefix_length": 16, "gateway": "10.0.2.1",
			"global_ipv6_address": "", "global_ipv6_prefix_length": 0, "ipv6_gateway": "", "mac_address": "",
		},
		map[string]interface{}{
			"network_name": "tftest-c", "ip_address": "10.0.3.2", "ip_prefix_length": 24, "gateway": "10.0.3.1",
			"global_ipv6_address": "", "global_ipv6_prefix_length": 0, "ipv6_gateway": "", "mac_address": "02:42:0a:00:03:02",
		},
	}

	// the order of a map differs from one iteration to the next
	for i := 0; i < 20; i++ {
		if got := flattenContainerNetworks(settings); !reflect.DeepEqual(got, want) {
			t.Fatalf("expected the networks sorted by their name %#v, got %#v", want, got)
		}
	}
}

func TestContainerImageForState(t *testing.T) {
	const imageID = "sha256:95f45f955052d6485b34fb167a1b938e3dd684b4fc43115a77faf23593d4c513"

	inspect := func(configImage string) container.InspectResponse {
		return container.InspectResponse{
			ContainerJSONBase: &container.ContainerJSONBase{Image: imageID},
			Config:            &container.Config{Image: configImage},
		}
	}
	resolve := func(image string) string {
		if image == "localhost/tftest:1.0" || image == "busybox@sha256:98ad9d1a2be345201bb0709b0d38655eb1b370145c7d94ca1fe9c421f76e245a" {
			return imageID
		}
		return ""
	}

	tests := []struct {
		name           string
		configured     string
		reported       string
		resolveImageID func(string) string
		want           string
	}{
		{name: "docker: name as configured", configured: "busybox:1.35.0", reported: "busybox:1.35.0", want: "busybox:1.35.0"},
		{name: "docker: image ID", configured: imageID, reported: imageID, want: imageID},
		{name: "docker: image ID configured, name reported", configured: "sha256:0000", reported: "busybox:1.35.0", want: imageID},
		{name: "docker: another image", configured: "busybox:1.35.0", reported: "nginx:latest", want: "nginx:latest"},
		{name: "docker: import", configured: "", reported: "busybox:1.35.0", want: "busybox:1.35.0"},
		{name: "podman: fully qualified name reported", configured: "busybox:1.35.0", reported: "docker.io/library/busybox:1.35.0", resolveImageID: resolve, want: "busybox:1.35.0"},
		{name: "podman: implicit tag", configured: "busybox", reported: "docker.io/library/busybox:latest", resolveImageID: resolve, want: "busybox"},
		{name: "podman: image ID", configured: imageID, reported: "docker.io/library/busybox:1.35.0", resolveImageID: resolve, want: imageID},
		{name: "podman: digest", configured: "busybox@sha256:98ad9d1a2be345201bb0709b0d38655eb1b370145c7d94ca1fe9c421f76e245a", reported: "docker.io/library/busybox:1.35.0", resolveImageID: resolve, want: "busybox@sha256:98ad9d1a2be345201bb0709b0d38655eb1b370145c7d94ca1fe9c421f76e245a"},
		{name: "podman: name which resolves to the image", configured: "localhost/tftest:1.0", reported: "docker.io/library/busybox:1.35.0", resolveImageID: resolve, want: "localhost/tftest:1.0"},
		{name: "podman: another image", configured: "nginx:latest", reported: "docker.io/library/busybox:1.35.0", resolveImageID: resolve, want: "docker.io/library/busybox:1.35.0"},
		{name: "podman: import", configured: "", reported: "docker.io/library/busybox:1.35.0", resolveImageID: resolve, want: imageID},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := containerImageForState(test.configured, inspect(test.reported), test.resolveImageID); got != test.want {
				t.Fatalf("expected %q, got %q", test.want, got)
			}
		})
	}
}

func TestContainerPlatformForState(t *testing.T) {
	tests := []struct {
		configured string
		reported   string
		want       string
	}{
		{configured: "", reported: "linux", want: "linux"},
		{configured: "linux", reported: "linux", want: "linux"},
		{configured: "linux/amd64", reported: "linux", want: "linux/amd64"},
		{configured: "linux/arm64/v8", reported: "linux", want: "linux/arm64/v8"},
		{configured: "windows/amd64", reported: "linux", want: "linux"},
		{configured: "linux/amd64", reported: "", want: ""},
		{configured: "not a platform", reported: "linux", want: "linux"},
	}

	for _, test := range tests {
		t.Run(test.configured+"/"+test.reported, func(t *testing.T) {
			if got := containerPlatformForState(test.configured, test.reported); got != test.want {
				t.Fatalf("expected %q, got %q", test.want, got)
			}
		})
	}
}

func TestStopSignalForState(t *testing.T) {
	tests := []struct {
		configured string
		reported   string
		want       string
	}{
		{configured: "", reported: "", want: ""},
		{configured: "", reported: "15", want: "15"},
		{configured: "SIGTERM", reported: "SIGTERM", want: "SIGTERM"},
		{configured: "SIGTERM", reported: "15", want: "SIGTERM"},
		{configured: "term", reported: "15", want: "term"},
		{configured: "SIGQUIT", reported: "3", want: "SIGQUIT"},
		{configured: "9", reported: "SIGKILL", want: "9"},
		{configured: "SIGRTMIN+3", reported: "37", want: "SIGRTMIN+3"},
		{configured: "SIGRTMAX-1", reported: "63", want: "SIGRTMAX-1"},
		{configured: "SIGUSR1", reported: "10", want: "SIGUSR1"},
		{configured: "SIGTERM", reported: "9", want: "9"},
		{configured: "SIGTERM", reported: "SIGKILL", want: "SIGKILL"},
		{configured: "SIGNOPE", reported: "15", want: "15"},
		{configured: "SIGTERM+1", reported: "16", want: "16"},
	}

	for _, test := range tests {
		t.Run(test.configured+"/"+test.reported, func(t *testing.T) {
			if got := stopSignalForState(test.configured, test.reported); got != test.want {
				t.Fatalf("expected %q, got %q", test.want, got)
			}
		})
	}
}

func TestContainerHasHealthcheck(t *testing.T) {
	healthcheck := &container.HealthConfig{Test: []string{"CMD", "true"}}

	tests := []struct {
		name   string
		health *container.Health
		config *container.HealthConfig
		want   bool
	}{
		{name: "docker: no healthcheck", want: false},
		{name: "docker: starting", health: &container.Health{Status: container.Starting}, config: healthcheck, want: true},
		{name: "docker: healthcheck of the image", health: &container.Health{Status: container.Healthy}, want: true},
		{name: "podman 4: no healthcheck", health: &container.Health{}, want: false},
		{name: "podman 4: healthcheck without a status yet", health: &container.Health{}, config: healthcheck, want: true},
		{name: "podman 4: disabled healthcheck", health: &container.Health{}, config: &container.HealthConfig{}, want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			inspect := container.InspectResponse{
				ContainerJSONBase: &container.ContainerJSONBase{State: &container.State{Health: test.health}},
				Config:            &container.Config{Healthcheck: test.config},
			}
			if got := containerHasHealthcheck(inspect); got != test.want {
				t.Fatalf("expected %t, got %t", test.want, got)
			}
		})
	}

	if containerHasHealthcheck(container.InspectResponse{}) {
		t.Fatalf("expected no healthcheck for an empty inspect response")
	}
}

func TestExpandContainerMounts(t *testing.T) {
	d := schema.TestResourceDataRaw(t, resourceDockerContainer().Schema, map[string]interface{}{
		"name":  "tf-test",
		"image": "busybox:1.35.0",
		"mounts": []interface{}{
			map[string]interface{}{
				"type":           "volume",
				"source":         "tftest-vol",
				"target":         "/vol",
				"read_only":      true,
				"volume_options": []interface{}{map[string]interface{}{"no_copy": true, "driver_name": "local"}},
			},
			map[string]interface{}{
				"type":         "bind",
				"source":       "/tmp",
				"target":       "/bind",
				"bind_options": []interface{}{map[string]interface{}{"propagation": "rslave"}},
			},
			map[string]interface{}{
				"type":          "tmpfs",
				"target":        "/tmpfs",
				"tmpfs_options": []interface{}{map[string]interface{}{"size_bytes": 1048576, "mode": 511}},
			},
		},
	})

	mounts := expandContainerMounts(d.Get("mounts").(*schema.Set))
	if len(mounts) != 3 {
		t.Fatalf("expected 3 mounts, got %#v", mounts)
	}

	for _, m := range mounts {
		switch m.Type {
		case mount.TypeVolume:
			if m.Source != "tftest-vol" || m.Target != "/vol" || !m.ReadOnly || m.VolumeOptions == nil || !m.VolumeOptions.NoCopy ||
				m.VolumeOptions.DriverConfig == nil || m.VolumeOptions.DriverConfig.Name != "local" || m.VolumeOptions.Subpath != "" {
				t.Errorf("unexpected volume mount: %#v", m)
			}
		case mount.TypeBind:
			if m.Source != "/tmp" || m.Target != "/bind" || m.ReadOnly || m.BindOptions == nil || m.BindOptions.Propagation != mount.PropagationRSlave {
				t.Errorf("unexpected bind mount: %#v", m)
			}
		case mount.TypeTmpfs:
			if m.Target != "/tmpfs" || m.TmpfsOptions == nil || m.TmpfsOptions.SizeBytes != 1048576 || m.TmpfsOptions.Mode != 0o777 {
				t.Errorf("unexpected tmpfs mount: %#v", m)
			}
		default:
			t.Errorf("unexpected mount: %#v", m)
		}
	}

	if mounts := expandContainerMounts(nil); len(mounts) != 0 {
		t.Fatalf("expected no mounts, got %#v", mounts)
	}
}

// TestExpandContainerMounts_emptyOptionBlocks checks that the options of a mount may be an empty
// block, which is nil in the set of the mounts.
func TestExpandContainerMounts_emptyOptionBlocks(t *testing.T) {
	hash := func(interface{}) int { return 0 }
	for _, mountType := range []mount.Type{mount.TypeBind, mount.TypeVolume, mount.TypeTmpfs} {
		t.Run(string(mountType), func(t *testing.T) {
			mounts := expandContainerMounts(schema.NewSet(hash, []interface{}{map[string]interface{}{
				"type":           string(mountType),
				"source":         "tftest-source",
				"target":         "/target",
				"bind_options":   []interface{}{nil},
				"volume_options": []interface{}{nil},
				"tmpfs_options":  []interface{}{nil},
			}}))
			if len(mounts) != 1 {
				t.Fatalf("expected 1 mount, got %#v", mounts)
			}

			m := mounts[0]
			if m.Type != mountType || m.Target != "/target" {
				t.Fatalf("unexpected mount: %#v", m)
			}
			if (mountType == mount.TypeBind) != (m.BindOptions != nil && *m.BindOptions == mount.BindOptions{}) {
				t.Errorf("expected empty bind options for a bind mount only, got %#v", m.BindOptions)
			}
			if (mountType == mount.TypeVolume) != (m.VolumeOptions != nil && m.VolumeOptions.DriverConfig == nil && !m.VolumeOptions.NoCopy) {
				t.Errorf("expected empty volume options for a volume mount only, got %#v", m.VolumeOptions)
			}
			if (mountType == mount.TypeTmpfs) != (m.TmpfsOptions != nil && m.TmpfsOptions.SizeBytes == 0 && m.TmpfsOptions.Mode == 0) {
				t.Errorf("expected empty tmpfs options for a tmpfs mount only, got %#v", m.TmpfsOptions)
			}
		})
	}
}

func TestContainerCapabilitiesForState(t *testing.T) {
	tests := []struct {
		name           string
		configuredAdd  []string
		configuredDrop []string
		reportedAdd    []string
		reportedDrop   []string
		wantConfigured bool
	}{
		{name: "equal", configuredAdd: []string{"ALL"}, configuredDrop: []string{"CAP_SYS_ADMIN"}, reportedAdd: []string{"ALL"}, reportedDrop: []string{"CAP_SYS_ADMIN"}, wantConfigured: true},
		{name: "docker adds the prefix", configuredAdd: []string{"NET_ADMIN", "CAP_SYS_TIME"}, configuredDrop: []string{"CAP_CHOWN", "mknod"}, reportedAdd: []string{"CAP_SYS_TIME", "CAP_NET_ADMIN"}, reportedDrop: []string{"CAP_CHOWN", "CAP_MKNOD"}, wantConfigured: true},
		{name: "podman removes the prefix", configuredAdd: []string{"CAP_NET_ADMIN"}, configuredDrop: []string{"CAP_KILL"}, reportedAdd: []string{"NET_ADMIN"}, reportedDrop: []string{"KILL"}, wantConfigured: true},
		{name: "nothing dropped", configuredAdd: []string{"NET_ADMIN"}, configuredDrop: []string{}, reportedAdd: []string{"CAP_NET_ADMIN"}, reportedDrop: nil, wantConfigured: true},
		{name: "another capability added", configuredAdd: []string{"NET_ADMIN"}, reportedAdd: []string{"CAP_NET_ADMIN", "CAP_SYS_TIME"}},
		{name: "a capability is missing", configuredAdd: []string{"NET_ADMIN", "SYS_TIME"}, reportedAdd: []string{"CAP_NET_ADMIN"}},
		{name: "another capability dropped", configuredAdd: []string{"NET_ADMIN"}, configuredDrop: []string{"KILL"}, reportedAdd: []string{"CAP_NET_ADMIN"}, reportedDrop: []string{"CAP_CHOWN"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gotAdd, gotDrop := containerCapabilitiesForState(test.configuredAdd, test.configuredDrop, test.reportedAdd, test.reportedDrop)
			wantAdd, wantDrop := test.reportedAdd, test.reportedDrop
			if test.wantConfigured {
				wantAdd, wantDrop = test.configuredAdd, test.configuredDrop
			}
			if !reflect.DeepEqual(gotAdd, wantAdd) || !reflect.DeepEqual(gotDrop, wantDrop) {
				t.Fatalf("expected add %v and drop %v, got add %v and drop %v", wantAdd, wantDrop, gotAdd, gotDrop)
			}
		})
	}
}

func TestConnectedNetworksAdvanced(t *testing.T) {
	// the networks as they are known to the engine: name => ID
	networks := map[string]string{"frontend": "id-frontend", "backend": "id-backend"}
	resolveNetwork := func(nameOrID string) (string, string, bool) {
		for name, id := range networks {
			if nameOrID == name || nameOrID == id {
				return name, id, true
			}
		}
		return "", "", false
	}
	configured := func(names ...string) []interface{} {
		configuredNetworks := make([]interface{}, 0, len(names))
		for _, name := range names {
			configuredNetworks = append(configuredNetworks, map[string]interface{}{"name": name, "ipv4_address": "10.0.0.2"})
		}
		return configuredNetworks
	}
	// Docker reports the ID of the network of an endpoint, Podman its name
	dockerEndpoints := func(names ...string) map[string]*network.EndpointSettings {
		endpoints := map[string]*network.EndpointSettings{}
		for _, name := range names {
			endpoints[name] = &network.EndpointSettings{NetworkID: networks[name]}
		}
		return endpoints
	}
	podmanEndpoints := func(names ...string) map[string]*network.EndpointSettings {
		endpoints := map[string]*network.EndpointSettings{}
		for _, name := range names {
			endpoints[name] = &network.EndpointSettings{NetworkID: name}
		}
		return endpoints
	}

	tests := []struct {
		name          string
		configured    []interface{}
		endpoints     map[string]*network.EndpointSettings
		withoutLookup bool
		want          []interface{}
	}{
		{name: "connected by name on docker", configured: configured("frontend", "backend"), endpoints: dockerEndpoints("frontend", "backend"), want: configured("frontend", "backend")},
		{name: "connected by id on docker", configured: configured("id-frontend", "id-backend"), endpoints: dockerEndpoints("frontend", "backend"), want: configured("id-frontend", "id-backend")},
		{name: "connected by name on podman", configured: configured("frontend", "backend"), endpoints: podmanEndpoints("frontend", "backend"), want: configured("frontend", "backend")},
		{name: "connected by id on podman", configured: configured("id-frontend", "id-backend"), endpoints: podmanEndpoints("frontend", "backend"), want: configured("id-frontend", "id-backend")},
		{name: "additional networks are ignored", configured: configured("frontend"), endpoints: dockerEndpoints("frontend", "backend"), want: configured("frontend")},
		{name: "an endpoint without settings", configured: configured("frontend"), endpoints: map[string]*network.EndpointSettings{"frontend": nil}, want: configured("frontend")},
		{name: "disconnected by name on docker", configured: configured("frontend", "backend"), endpoints: dockerEndpoints("frontend"), want: configured("frontend")},
		{name: "disconnected by id on docker", configured: configured("id-frontend", "id-backend"), endpoints: dockerEndpoints("backend"), want: configured("id-backend")},
		{name: "disconnected by name on podman", configured: configured("frontend", "backend"), endpoints: podmanEndpoints("frontend"), want: configured("frontend")},
		{name: "disconnected by id on podman", configured: configured("id-frontend", "id-backend"), endpoints: podmanEndpoints("backend"), want: configured("id-backend")},
		{name: "disconnected from all networks", configured: configured("frontend", "backend"), endpoints: nil, want: configured()},
		{name: "an unknown network counts as connected", configured: configured("frontend", "unknown"), endpoints: dockerEndpoints("frontend"), want: configured("frontend", "unknown")},
		{name: "without a lookup a missing network counts as connected", configured: configured("frontend", "backend"), endpoints: dockerEndpoints("frontend"), withoutLookup: true, want: configured("frontend", "backend")},
		{name: "nothing configured", configured: configured(), endpoints: dockerEndpoints("frontend"), want: configured()},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			lookup := resolveNetwork
			if test.withoutLookup {
				lookup = nil
			}

			got, disconnected := connectedNetworksAdvanced(test.configured, test.endpoints, lookup)
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("expected the connected networks %v, got %v", test.want, got)
			}
			if wantDisconnected := len(test.want) != len(test.configured); disconnected != wantDisconnected {
				t.Fatalf("expected disconnected to be %t, got %t", wantDisconnected, disconnected)
			}
		})
	}
}

func TestNewlyConnectedNetworks(t *testing.T) {
	// the networks as they are known to the engine: name => ID
	networks := map[string]string{"frontend": "id-frontend", "backend": "id-backend", "bridge": "id-bridge"}
	resolveNetwork := func(nameOrID string) (string, string, bool) {
		for name, id := range networks {
			if nameOrID == name || nameOrID == id {
				return name, id, true
			}
		}
		return "", "", false
	}
	configured := func(names ...string) []interface{} {
		configuredNetworks := make([]interface{}, 0, len(names))
		for _, name := range names {
			configuredNetworks = append(configuredNetworks, map[string]interface{}{"name": name})
		}
		return configuredNetworks
	}
	// Docker reports the ID of the network of an endpoint, Podman its name
	dockerEndpoints := func(names ...string) map[string]*network.EndpointSettings {
		endpoints := map[string]*network.EndpointSettings{}
		for _, name := range names {
			endpoints[name] = &network.EndpointSettings{NetworkID: networks[name]}
		}
		return endpoints
	}
	podmanEndpoints := func(names ...string) map[string]*network.EndpointSettings {
		endpoints := map[string]*network.EndpointSettings{}
		for _, name := range names {
			endpoints[name] = &network.EndpointSettings{NetworkID: name}
		}
		return endpoints
	}

	tests := []struct {
		name          string
		configured    []interface{}
		known         []string
		endpoints     map[string]*network.EndpointSettings
		withoutLookup bool
		want          []string
	}{
		{name: "nothing connected on docker", configured: configured("frontend"), known: []string{"frontend"}, endpoints: dockerEndpoints("frontend"), want: []string{}},
		{name: "nothing connected on podman", configured: configured("frontend"), known: []string{"frontend"}, endpoints: podmanEndpoints("frontend"), want: []string{}},
		{name: "connected on docker", configured: configured("frontend"), known: []string{"frontend"}, endpoints: dockerEndpoints("frontend", "backend"), want: []string{"backend"}},
		{name: "connected on podman", configured: configured("frontend"), known: []string{"frontend"}, endpoints: podmanEndpoints("frontend", "backend"), want: []string{"backend"}},
		{name: "connected to several networks", configured: configured("frontend"), known: []string{"frontend"}, endpoints: dockerEndpoints("frontend", "bridge", "backend"), want: []string{"backend", "bridge"}},
		{name: "connected without configured networks", configured: configured(), known: []string{"bridge"}, endpoints: dockerEndpoints("bridge", "backend"), want: []string{"backend"}},
		{name: "the network of the network mode is known", configured: configured("backend"), known: []string{"frontend", "backend"}, endpoints: dockerEndpoints("frontend", "backend"), want: []string{}},
		{name: "configured by id on docker", configured: configured("id-frontend"), known: []string{"bridge"}, endpoints: dockerEndpoints("frontend", "bridge"), want: []string{}},
		{name: "configured by id on podman", configured: configured("id-frontend"), known: []string{"podman"}, endpoints: podmanEndpoints("frontend", "podman"), want: []string{}},
		{name: "configured by id on podman without a lookup", configured: configured("id-frontend"), known: []string{"podman"}, endpoints: podmanEndpoints("frontend", "podman"), withoutLookup: true, want: []string{"frontend"}},
		{name: "a network of the state stays in the state", configured: configured("frontend", "backend"), known: []string{"frontend"}, endpoints: dockerEndpoints("frontend", "backend"), want: []string{}},
		{name: "an endpoint without settings", configured: configured("frontend"), known: []string{"frontend"}, endpoints: map[string]*network.EndpointSettings{"frontend": nil, "backend": nil}, want: []string{"backend"}},
		{name: "no known networks", configured: configured("frontend"), endpoints: dockerEndpoints("frontend", "backend")},
		{name: "disconnected only", configured: configured("frontend"), known: []string{"frontend", "backend"}, endpoints: dockerEndpoints("frontend"), want: []string{}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			lookup := resolveNetwork
			if test.withoutLookup {
				lookup = nil
			}

			if got := newlyConnectedNetworks(test.configured, test.known, test.endpoints, lookup); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("expected the newly connected networks %#v, got %#v", test.want, got)
			}
		})
	}
}

func TestContainerNetworkDataNames(t *testing.T) {
	networkData := []interface{}{
		map[string]interface{}{"network_name": "frontend", "ip_address": "10.0.0.2"},
		map[string]interface{}{"network_name": "", "ip_address": "10.0.1.2"},
		map[string]interface{}{"network_name": "backend"},
		nil,
	}
	if got, want := containerNetworkDataNames(networkData), []string{"frontend", "backend"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("expected the networks %#v, got %#v", want, got)
	}
	if got := containerNetworkDataNames(nil); len(got) != 0 {
		t.Fatalf("expected no networks without network data, got %#v", got)
	}
}
