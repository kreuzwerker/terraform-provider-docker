package provider

import (
	"reflect"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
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
