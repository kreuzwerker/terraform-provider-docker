package provider

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/go-units"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

// podmanDefaultContainer returns a container as the Docker-compatible API of Podman 4.9.3
// reports it if it was created with the defaults of the provider.
func podmanDefaultContainer() container.InspectResponse {
	return container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{
			ID:    "ca57135ed024889f6237ebf5b3331c1e4b8316225f5efb4d09c4fdb262c53641",
			Image: "sha256:95f45f955052d6485b34fb167a1b938e3dd684b4fc43115a77faf23593d4c513",
			Name:  "/tf-test",
			State: &container.State{Running: true, Health: &container.Health{}},
			HostConfig: &container.HostConfig{
				Binds:       []string{},
				LogConfig:   container.LogConfig{Type: "journald"},
				NetworkMode: "bridge",
				CapAdd:      []string{},
				CapDrop:     []string{},
				IpcMode:     "shareable",
				PidMode:     "private",
				SecurityOpt: []string{},
				ShmSize:     65536000,
				Runtime:     "oci",
				Resources: container.Resources{
					Devices: []container.DeviceMapping{},
					Ulimits: []*units.Ulimit{
						{Name: "RLIMIT_NOFILE", Hard: 1048576, Soft: 1048576},
						{Name: "RLIMIT_NPROC", Hard: 19512, Soft: 19512},
					},
				},
			},
		},
		Mounts: []container.MountPoint{},
		Config: &container.Config{
			Hostname:   "ca57135ed024",
			Image:      "docker.io/library/busybox:1.35.0",
			WorkingDir: "/",
			StopSignal: "15",
		},
		NetworkSettings: &container.NetworkSettings{
			Networks: map[string]*network.EndpointSettings{
				"podman": {NetworkID: "podman", Aliases: []string{"ca57135ed024"}},
			},
		},
	}
}

func testContainerResourceData(t *testing.T, raw map[string]interface{}) *schema.ResourceData {
	t.Helper()

	if _, ok := raw["name"]; !ok {
		raw["name"] = "tf-test"
	}
	if _, ok := raw["image"]; !ok {
		raw["image"] = "busybox:1.35.0"
	}

	return schema.TestResourceDataRaw(t, resourceDockerContainer().Schema, raw)
}

func TestPodmanContainerForState_defaults(t *testing.T) {
	d := testContainerResourceData(t, map[string]interface{}{})
	reported := podmanDefaultContainer()

	got := podmanContainerForState(d, reported, podmanContainerLookups{})

	if !reflect.DeepEqual(got.HostConfig, reported.HostConfig) { //nolint:staticcheck
		t.Fatalf("expected the host config of a default container to be unchanged, got %#v", got.HostConfig) //nolint:staticcheck
	}
	if !reflect.DeepEqual(got.Config, reported.Config) {
		t.Fatalf("expected the config of a default container to be unchanged, got %#v", got.Config)
	}
}

func TestPodmanContainerForState_keepsConfiguredSettings(t *testing.T) {
	d := testContainerResourceData(t, map[string]interface{}{
		"domainname":          "example.org",
		"runtime":             "crun",
		"log_driver":          "json-file",
		"log_opts":            map[string]interface{}{"max-size": "10m"},
		"sysctls":             map[string]interface{}{"net.ipv4.ip_forward": "1"},
		"storage_opts":        map[string]interface{}{"size": "1G"},
		"device_cgroup_rules": []interface{}{"c 1:3 rwm"},
		"userns_mode":         "host",
		"memory":              256,
		"memory_swap":         -1,
		"security_opts":       []interface{}{"no-new-privileges:true", "label=disable"},
		"capabilities": []interface{}{
			map[string]interface{}{
				"add":  []interface{}{"ALL"},
				"drop": []interface{}{"CAP_SYS_ADMIN"},
			},
		},
		"ulimit": []interface{}{
			map[string]interface{}{"name": "nofile", "soft": 2000, "hard": 4000},
		},
		"devices": []interface{}{
			map[string]interface{}{"host_path": "/dev/zero", "container_path": "/dev/zero2", "permissions": "rw"},
		},
	})

	reported := podmanDefaultContainer()
	reported.HostConfig.LogConfig.Type = "json-file"                                                                  //nolint:staticcheck
	reported.HostConfig.Memory = 256 * 1024 * 1024                                                                    //nolint:staticcheck
	reported.HostConfig.MemorySwap = 512 * 1024 * 1024                                                                //nolint:staticcheck
	reported.HostConfig.SecurityOpt = []string{"no-new-privileges", "label=disable"}                                  //nolint:staticcheck
	reported.HostConfig.CapAdd = []string{"AUDIT_CONTROL", "NET_ADMIN", "SYS_TIME"}                                   //nolint:staticcheck
	reported.HostConfig.Devices = []container.DeviceMapping{{PathOnHost: "/dev/zero", PathInContainer: "/dev/zero2"}} //nolint:staticcheck

	got := podmanContainerForState(d, reported, podmanContainerLookups{})
	hostConfig := got.HostConfig //nolint:staticcheck

	if got.Config.Domainname != "example.org" {
		t.Errorf("unexpected domainname: %q", got.Config.Domainname)
	}
	if hostConfig.Runtime != "crun" {
		t.Errorf("unexpected runtime: %q", hostConfig.Runtime)
	}
	if !reflect.DeepEqual(hostConfig.LogConfig.Config, map[string]string{"max-size": "10m"}) {
		t.Errorf("unexpected log opts: %#v", hostConfig.LogConfig.Config)
	}
	if !reflect.DeepEqual(hostConfig.Sysctls, map[string]string{"net.ipv4.ip_forward": "1"}) {
		t.Errorf("unexpected sysctls: %#v", hostConfig.Sysctls)
	}
	if !reflect.DeepEqual(hostConfig.StorageOpt, map[string]string{"size": "1G"}) {
		t.Errorf("unexpected storage opts: %#v", hostConfig.StorageOpt)
	}
	if !reflect.DeepEqual(hostConfig.DeviceCgroupRules, []string{"c 1:3 rwm"}) {
		t.Errorf("unexpected device cgroup rules: %#v", hostConfig.DeviceCgroupRules)
	}
	if hostConfig.UsernsMode != "host" {
		t.Errorf("unexpected userns mode: %q", hostConfig.UsernsMode)
	}
	if hostConfig.MemorySwap != -1 {
		t.Errorf("unexpected memory swap: %d", hostConfig.MemorySwap)
	}
	securityOpts := append([]string{}, hostConfig.SecurityOpt...)
	sort.Strings(securityOpts)
	if !reflect.DeepEqual(securityOpts, []string{"label=disable", "no-new-privileges:true"}) {
		t.Errorf("unexpected security opts: %#v", hostConfig.SecurityOpt)
	}
	if !reflect.DeepEqual([]string(hostConfig.CapAdd), []string{"ALL"}) || !reflect.DeepEqual([]string(hostConfig.CapDrop), []string{"CAP_SYS_ADMIN"}) {
		t.Errorf("unexpected capabilities: add %#v, drop %#v", hostConfig.CapAdd, hostConfig.CapDrop)
	}
	if !reflect.DeepEqual(hostConfig.Ulimits, []*units.Ulimit{{Name: "nofile", Soft: 2000, Hard: 4000}}) {
		t.Errorf("unexpected ulimits: %#v", hostConfig.Ulimits)
	}
	if !reflect.DeepEqual(hostConfig.Devices, []container.DeviceMapping{{PathOnHost: "/dev/zero", PathInContainer: "/dev/zero2", CgroupPermissions: "rw"}}) {
		t.Errorf("unexpected devices: %#v", hostConfig.Devices)
	}

	// the reported container must not be modified
	if reported.HostConfig.Runtime != "oci" || reported.Config.Domainname != "" || len(reported.HostConfig.Ulimits) != 2 { //nolint:staticcheck
		t.Errorf("the reported container was modified")
	}
}

func TestPodmanContainerForState_reportsDrift(t *testing.T) {
	d := testContainerResourceData(t, map[string]interface{}{
		"runtime":       "crun",
		"memory":        256,
		"memory_swap":   -1,
		"security_opts": []interface{}{"label=disable"},
		"capabilities": []interface{}{
			map[string]interface{}{
				"add":  []interface{}{"NET_ADMIN"},
				"drop": []interface{}{},
			},
		},
	})

	reported := podmanDefaultContainer()
	reported.HostConfig.Runtime = "kata"                             //nolint:staticcheck
	reported.HostConfig.Memory = 256 * 1024 * 1024                   //nolint:staticcheck
	reported.HostConfig.MemorySwap = 1024 * 1024 * 1024              //nolint:staticcheck
	reported.HostConfig.SecurityOpt = []string{"seccomp=unconfined"} //nolint:staticcheck
	reported.HostConfig.CapAdd = []string{"SYS_TIME"}                //nolint:staticcheck

	got := podmanContainerForState(d, reported, podmanContainerLookups{})
	hostConfig := got.HostConfig //nolint:staticcheck

	if hostConfig.Runtime != "kata" {
		t.Errorf("unexpected runtime: %q", hostConfig.Runtime)
	}
	if hostConfig.MemorySwap != 1024*1024*1024 {
		t.Errorf("unexpected memory swap: %d", hostConfig.MemorySwap)
	}
	if !reflect.DeepEqual(hostConfig.SecurityOpt, []string{"seccomp=unconfined"}) {
		t.Errorf("unexpected security opts: %#v", hostConfig.SecurityOpt)
	}
	if !reflect.DeepEqual([]string(hostConfig.CapAdd), []string{"SYS_TIME"}) {
		t.Errorf("unexpected added capabilities: %#v", hostConfig.CapAdd)
	}
}

func TestPodmanContainerForState_network(t *testing.T) {
	d := testContainerResourceData(t, map[string]interface{}{"network_mode": "tftest-net"})

	reported := podmanDefaultContainer()
	reported.NetworkSettings.Networks = map[string]*network.EndpointSettings{
		"tftest-net": {NetworkID: "tftest-net"},
	}
	if got := podmanContainerForState(d, reported, podmanContainerLookups{}); got.HostConfig.NetworkMode != "tftest-net" { //nolint:staticcheck
		t.Errorf("unexpected network mode: %q", got.HostConfig.NetworkMode) //nolint:staticcheck
	}

	// the container is attached to another network
	if got := podmanContainerForState(d, podmanDefaultContainer(), podmanContainerLookups{}); got.HostConfig.NetworkMode != "bridge" { //nolint:staticcheck
		t.Errorf("unexpected network mode: %q", got.HostConfig.NetworkMode) //nolint:staticcheck
	}
}

func TestPodmanContainerForState_mounts(t *testing.T) {
	d := testContainerResourceData(t, map[string]interface{}{
		"tmpfs": map[string]interface{}{"/t1": "rw,noexec,nosuid"},
		"mounts": []interface{}{
			map[string]interface{}{"type": "volume", "source": "tftest-vol", "target": "/mvol", "read_only": true},
			map[string]interface{}{"type": "tmpfs", "target": "/mtmp"},
			map[string]interface{}{"type": "bind", "source": "/tmp", "target": "/gone"},
		},
	})

	reported := podmanDefaultContainer()
	reported.HostConfig.Tmpfs = map[string]string{ //nolint:staticcheck
		"/t1":   "rw,noexec,nosuid,rprivate,nodev,tmpcopyup",
		"/mtmp": "rw,rprivate,nosuid,nodev,tmpcopyup",
	}
	reported.Mounts = []container.MountPoint{
		{Type: mount.TypeVolume, Name: "tftest-vol", Source: "/var/lib/containers/storage/volumes/tftest-vol/_data", Destination: "/mvol", Driver: "local", RW: false, Propagation: "rprivate"},
		{Type: mount.TypeVolume, Name: "volume-of-the-volumes-attribute", Destination: "/data", Driver: "local", RW: true},
	}

	got := podmanContainerForState(d, reported, podmanContainerLookups{})
	hostConfig := got.HostConfig //nolint:staticcheck

	if !reflect.DeepEqual(hostConfig.Tmpfs, map[string]string{"/t1": "rw,noexec,nosuid"}) {
		t.Errorf("unexpected tmpfs: %#v", hostConfig.Tmpfs)
	}
	if len(hostConfig.Mounts) != 2 {
		t.Fatalf("expected 2 mounts, got %#v", hostConfig.Mounts)
	}
	for _, m := range hostConfig.Mounts {
		switch m.Type {
		case mount.TypeVolume:
			if m.Source != "tftest-vol" || m.Target != "/mvol" || !m.ReadOnly {
				t.Errorf("unexpected volume mount: %#v", m)
			}
		case mount.TypeTmpfs:
			if m.Target != "/mtmp" {
				t.Errorf("unexpected tmpfs mount: %#v", m)
			}
		default:
			t.Errorf("unexpected mount: %#v", m)
		}
	}
	if len(reported.HostConfig.Tmpfs) != 2 || len(reported.HostConfig.Mounts) != 0 { //nolint:staticcheck
		t.Errorf("the reported container was modified")
	}

	// the volume is mounted writable and the tmpfs mount has other options
	reported.Mounts[0].RW = true
	reported.HostConfig.Tmpfs["/t1"] = "rw,rprivate,tmpcopyup" //nolint:staticcheck
	got = podmanContainerForState(d, reported, podmanContainerLookups{})
	hostConfig = got.HostConfig //nolint:staticcheck
	if !reflect.DeepEqual(hostConfig.Tmpfs, map[string]string{"/t1": "rw,rprivate,tmpcopyup"}) {
		t.Errorf("unexpected tmpfs: %#v", hostConfig.Tmpfs)
	}
	for _, m := range hostConfig.Mounts {
		if m.Type == mount.TypeVolume && m.ReadOnly {
			t.Errorf("expected the volume mount to be reported as writable: %#v", m)
		}
	}
}

func TestPodmanContainerForState_import(t *testing.T) {
	// nothing is configured when a container is imported
	d := schema.TestResourceDataRaw(t, resourceDockerContainer().Schema, map[string]interface{}{})
	d.SetId("ca57135ed024889f6237ebf5b3331c1e4b8316225f5efb4d09c4fdb262c53641")

	reported := podmanDefaultContainer()
	reported.HostConfig.Tmpfs = map[string]string{"/t1": "rw,rprivate,nosuid,nodev,tmpcopyup"} //nolint:staticcheck
	reported.Mounts = []container.MountPoint{
		{Type: "volume", Name: "tftest-vol", Destination: "/vol", RW: true},
	}

	got := podmanContainerForState(d, reported, podmanContainerLookups{})

	// the container is reported as it is
	if !reflect.DeepEqual(got.HostConfig, reported.HostConfig) { //nolint:staticcheck
		t.Errorf("unexpected host config: %#v", got.HostConfig) //nolint:staticcheck
	}
	if !reflect.DeepEqual(got.Config, reported.Config) {
		t.Errorf("unexpected config: %#v", got.Config)
	}
}

func TestPodmanContainerCapabilities(t *testing.T) {
	podmanAll := []string{"AUDIT_CONTROL", "AUDIT_READ", "BPF", "MKNOD", "NET_ADMIN", "NET_RAW", "SYS_TIME"}
	podmanDefaultsDropped := []string{"DAC_OVERRIDE", "FOWNER", "FSETID", "KILL", "NET_BIND_SERVICE", "SETFCAP", "SETGID", "SETPCAP", "SETUID", "SYS_CHROOT"}

	tests := []struct {
		name           string
		configuredAdd  []string
		configuredDrop []string
		reportedAdd    []string
		reportedDrop   []string
		wantConfigured bool
	}{
		{name: "all added, one dropped", configuredAdd: []string{"ALL"}, configuredDrop: []string{"CAP_SYS_ADMIN"}, reportedAdd: podmanAll, reportedDrop: []string{}, wantConfigured: true},
		{name: "all added, the dropped one is reported as added", configuredAdd: []string{"ALL"}, configuredDrop: []string{"CAP_NET_ADMIN"}, reportedAdd: podmanAll, reportedDrop: []string{}},
		{name: "spelling", configuredAdd: []string{"cap_net_admin", "SYS_TIME"}, configuredDrop: []string{"chown", "CAP_KILL", "NET_RAW"}, reportedAdd: []string{"NET_ADMIN", "SYS_TIME"}, reportedDrop: []string{"CHOWN", "KILL"}, wantConfigured: true},
		{name: "all dropped, a default one added", configuredAdd: []string{"CHOWN"}, configuredDrop: []string{"ALL"}, reportedAdd: []string{}, reportedDrop: podmanDefaultsDropped, wantConfigured: true},
		{name: "all dropped, the added one is reported as dropped", configuredAdd: []string{"KILL"}, configuredDrop: []string{"ALL"}, reportedAdd: []string{}, reportedDrop: podmanDefaultsDropped},
		{name: "nothing reported", configuredAdd: []string{"CHOWN"}, configuredDrop: []string{"MKNOD"}, reportedAdd: nil, reportedDrop: nil, wantConfigured: true},
		{name: "another capability added", configuredAdd: []string{"NET_ADMIN"}, reportedAdd: []string{"NET_ADMIN", "SYS_TIME"}},
		{name: "another capability dropped", configuredAdd: []string{"NET_ADMIN"}, configuredDrop: []string{"KILL"}, reportedAdd: []string{"NET_ADMIN"}, reportedDrop: []string{"CHOWN", "KILL"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gotAdd, gotDrop := podmanContainerCapabilities(test.configuredAdd, test.configuredDrop, test.reportedAdd, test.reportedDrop)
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

func TestPodmanContainerSecurityOpts(t *testing.T) {
	tests := []struct {
		name       string
		configured []string
		reported   []string
		privileged bool
		want       []string
	}{
		{name: "equal", configured: []string{"label=disable"}, reported: []string{"label=disable"}, want: []string{"label=disable"}},
		{name: "spelling and order", configured: []string{"apparmor=unconfined", "no-new-privileges:true"}, reported: []string{"no-new-privileges", "apparmor=unconfined"}, want: []string{"apparmor=unconfined", "no-new-privileges:true"}},
		{name: "privileged", configured: []string{"label=disable"}, reported: []string{"label=disable", "unmask=all"}, privileged: true, want: []string{"label=disable"}},
		{name: "unmask without privileged", configured: []string{"label=disable"}, reported: []string{"label=disable", "unmask=all"}, want: []string{"label=disable", "unmask=all"}},
		{name: "missing", configured: []string{"label=disable", "seccomp=unconfined"}, reported: []string{"label=disable"}, want: []string{"label=disable"}},
		{name: "different", configured: []string{"label=disable"}, reported: []string{"seccomp=unconfined"}, want: []string{"seccomp=unconfined"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := podmanContainerSecurityOpts(test.configured, test.reported, test.privileged)
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("expected %v, got %v", test.want, got)
			}
		})
	}
}

func TestPodmanUnappliedUlimits(t *testing.T) {
	configured := []*units.Ulimit{
		{Name: "nofile", Soft: 2000, Hard: 4000},
		{Name: "nproc", Soft: 512, Hard: 1024},
		{Name: "core", Soft: 0, Hard: 0},
	}
	reported := []*units.Ulimit{
		{Name: "RLIMIT_NOFILE", Soft: 2000, Hard: 4000},
		{Name: "RLIMIT_NPROC", Soft: 19512, Hard: 19512},
	}

	if got, want := podmanUnappliedUlimits(configured, reported), []string{"core", "nproc"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("expected %v, got %v", want, got)
	}
	if got := podmanUnappliedUlimits(nil, reported); len(got) != 0 {
		t.Fatalf("expected no unapplied ulimits, got %v", got)
	}
}

func TestPodmanContainerDevices(t *testing.T) {
	configured := []container.DeviceMapping{
		{PathOnHost: "/dev/zero", PathInContainer: "/dev/zero_test", CgroupPermissions: "rwm"},
		{PathOnHost: "/dev/null", PathInContainer: "/dev/null", CgroupPermissions: "r"},
	}

	// rootful Podman does not report the permissions
	rootful := []container.DeviceMapping{
		{PathOnHost: "/dev/null", PathInContainer: "/dev/null"},
		{PathOnHost: "/dev/zero", PathInContainer: "/dev/other"},
		{PathOnHost: "/dev/full", PathInContainer: "/dev/full"},
	}
	want := []container.DeviceMapping{
		{PathOnHost: "/dev/null", PathInContainer: "/dev/null", CgroupPermissions: "r"},
		{PathOnHost: "/dev/zero", PathInContainer: "/dev/other", CgroupPermissions: "rwm"},
		{PathOnHost: "/dev/full", PathInContainer: "/dev/full"},
	}
	if got := podmanContainerDevices(configured, rootful); !reflect.DeepEqual(got, want) {
		t.Fatalf("expected %#v, got %#v", want, got)
	}

	// Podman reports another device with the same device numbers, e.g. the RAM disk 1:3 for /dev/null
	aliased := []container.DeviceMapping{
		{PathOnHost: "/dev/zero", PathInContainer: "/dev/zero_test"},
		{PathOnHost: "/dev/ram3", PathInContainer: "/dev/null"},
	}
	if got := podmanContainerDevices(configured, aliased); !reflect.DeepEqual(got, configured) {
		t.Fatalf("expected the configured devices, got %#v", got)
	}

	// another device at the path in the container of a configured device, which is reported as well
	replaced := []container.DeviceMapping{
		{PathOnHost: "/dev/zero", PathInContainer: "/dev/zero_test"},
		{PathOnHost: "/dev/null", PathInContainer: "/dev/other"},
		{PathOnHost: "/dev/full", PathInContainer: "/dev/null"},
	}
	want = []container.DeviceMapping{
		{PathOnHost: "/dev/zero", PathInContainer: "/dev/zero_test", CgroupPermissions: "rwm"},
		{PathOnHost: "/dev/null", PathInContainer: "/dev/other", CgroupPermissions: "r"},
		{PathOnHost: "/dev/full", PathInContainer: "/dev/null"},
	}
	if got := podmanContainerDevices(configured, replaced); !reflect.DeepEqual(got, want) {
		t.Fatalf("expected %#v, got %#v", want, got)
	}

	// rootless Podman does not report the devices
	if got := podmanContainerDevices(configured, []container.DeviceMapping{}); !reflect.DeepEqual(got, configured) {
		t.Fatalf("expected the configured devices, got %#v", got)
	}
}

func TestPodmanContainerTmpfs(t *testing.T) {
	tmpfsMount := []mount.Mount{{Type: mount.TypeTmpfs, Target: "/mtmp"}}

	tests := []struct {
		name       string
		configured map[string]string
		reported   map[string]string
		mounts     []mount.Mount
		want       map[string]string
	}{
		{name: "nothing", want: nil},
		{name: "default options are added", configured: map[string]string{"/t1": "rw,noexec,nosuid"}, reported: map[string]string{"/t1": "rw,noexec,nosuid,rprivate,nodev,tmpcopyup"}, want: map[string]string{"/t1": "rw,noexec,nosuid"}},
		{name: "no options configured", configured: map[string]string{"/t1": ""}, reported: map[string]string{"/t1": "rw,rprivate,nosuid,nodev,tmpcopyup"}, want: map[string]string{"/t1": ""}},
		{name: "an option is missing", configured: map[string]string{"/t1": "rw,noexec,size=1m"}, reported: map[string]string{"/t1": "rw,noexec,rprivate"}, want: map[string]string{"/t1": "rw,noexec,rprivate"}},
		{name: "tmpfs of the mounts attribute", configured: map[string]string{"/t1": "rw"}, reported: map[string]string{"/t1": "rw,rprivate", "/mtmp": "rw,rprivate"}, mounts: tmpfsMount, want: map[string]string{"/t1": "rw"}},
		{name: "only tmpfs of the mounts attribute", reported: map[string]string{"/mtmp": "rw,rprivate"}, mounts: tmpfsMount, want: nil},
		{name: "not configured", reported: map[string]string{"/other": "rw,rprivate"}, want: map[string]string{"/other": "rw,rprivate"}},
		{name: "removed", configured: map[string]string{"/t1": "rw"}, reported: nil, want: nil},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := podmanContainerTmpfs(test.configured, test.reported, test.mounts)
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("expected %#v, got %#v", test.want, got)
			}
		})
	}
}

func TestPodmanContainerMounts(t *testing.T) {
	volumeMount := mount.Mount{Type: mount.TypeVolume, Source: "vol", Target: "/vol", ReadOnly: true, VolumeOptions: &mount.VolumeOptions{NoCopy: true}}
	bindMount := mount.Mount{Type: mount.TypeBind, Source: "/tmp/", Target: "/bind", BindOptions: &mount.BindOptions{Propagation: mount.PropagationRSlave}}
	anonymousMount := mount.Mount{Type: mount.TypeVolume, Target: "/anon"}
	tmpfsMount := mount.Mount{Type: mount.TypeTmpfs, Target: "/mtmp", TmpfsOptions: &mount.TmpfsOptions{SizeBytes: 1048576, Mode: 0o777}}

	volumePoint := container.MountPoint{Type: mount.TypeVolume, Name: "vol", Source: "/var/lib/containers/storage/volumes/vol/_data", Destination: "/vol", Driver: "local", RW: false, Propagation: mount.PropagationRPrivate}
	bindPoint := container.MountPoint{Type: mount.TypeBind, Source: "/tmp", Destination: "/bind", RW: true, Propagation: mount.PropagationRSlave}
	anonymousPoint := container.MountPoint{Type: mount.TypeVolume, Name: "e1da1a58059638dda47ba53e81a53d9bb6fffbb1dd45891ec6b74cd8c0af5057", Destination: "/anon", RW: true}
	unrelatedPoint := container.MountPoint{Type: mount.TypeVolume, Name: "from-volumes-attribute", Destination: "/data", RW: true}

	windowsBindMount := mount.Mount{Type: mount.TypeBind, Source: `C:\Users\me\data`, Target: "/windows"}
	windowsBindPoint := container.MountPoint{Type: mount.TypeBind, Source: "/mnt/c/Users/me/data", Destination: "/windows", RW: true, Propagation: mount.PropagationRPrivate}
	otherWindowsBindPoint := windowsBindPoint
	otherWindowsBindPoint.Source = "/mnt/d/Users/me/data"

	readWriteVolumePoint := volumePoint
	readWriteVolumePoint.RW = true
	otherBindPoint := bindPoint
	otherBindPoint.Propagation = mount.PropagationRPrivate

	tests := []struct {
		name       string
		configured []mount.Mount
		reported   []container.MountPoint
		tmpfs      map[string]string
		want       []mount.Mount
	}{
		{name: "nothing configured", reported: []container.MountPoint{unrelatedPoint}, want: []mount.Mount{}},
		{
			name:       "as configured",
			configured: []mount.Mount{volumeMount, bindMount, anonymousMount, tmpfsMount},
			reported:   []container.MountPoint{unrelatedPoint, anonymousPoint, bindPoint, volumePoint},
			tmpfs:      map[string]string{"/mtmp": "size=1048576,mode=777,rw,rprivate,nosuid,nodev,tmpcopyup"},
			want:       []mount.Mount{volumeMount, bindMount, anonymousMount, tmpfsMount},
		},
		{
			name:       "directory of a windows host as it is mounted in the podman machine",
			configured: []mount.Mount{windowsBindMount},
			reported:   []container.MountPoint{windowsBindPoint},
			want:       []mount.Mount{windowsBindMount},
		},
		{
			name:       "another directory of a windows host",
			configured: []mount.Mount{windowsBindMount},
			reported:   []container.MountPoint{otherWindowsBindPoint},
			want:       []mount.Mount{{Type: mount.TypeBind, Source: "/mnt/d/Users/me/data", Target: "/windows", ReadOnly: false}},
		},
		{
			name:       "not mounted",
			configured: []mount.Mount{volumeMount, tmpfsMount},
			reported:   []container.MountPoint{unrelatedPoint},
			want:       []mount.Mount{},
		},
		{
			name:       "mounted differently",
			configured: []mount.Mount{volumeMount, bindMount},
			reported:   []container.MountPoint{readWriteVolumePoint, otherBindPoint},
			want: []mount.Mount{
				{Type: mount.TypeVolume, Source: "vol", Target: "/vol", ReadOnly: false},
				{Type: mount.TypeBind, Source: "/tmp", Target: "/bind", ReadOnly: false, BindOptions: &mount.BindOptions{Propagation: mount.PropagationRPrivate}},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := podmanContainerMounts(test.configured, test.reported, test.tmpfs)
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("expected %#v, got %#v", test.want, got)
			}
		})
	}
}

func TestPodmanMachinePath(t *testing.T) {
	tests := map[string]string{
		`C:\Users\me\data`:  "/mnt/c/Users/me/data",
		`C:\Users\me\data\`: "/mnt/c/Users/me/data",
		"C:/Users/me/data":  "/mnt/c/Users/me/data",
		`d:\`:               "/mnt/d",
		"/home/me/data":     "",
		"data":              "",
		"C:data":            "",
		`1:\data`:           "",
		"":                  "",
	}

	for hostPath, want := range tests {
		if got := podmanMachinePath(hostPath); got != want {
			t.Errorf("podmanMachinePath(%q) = %q, want %q", hostPath, got, want)
		}
	}
}

func TestPodmanContainerNetworkMode(t *testing.T) {
	lookups := podmanContainerLookups{
		networkName: func(nameOrID string) string {
			if nameOrID == "9f3ac1a2b4c5" {
				return "tftest-net"
			}
			return ""
		},
		containerID: func(nameOrID string) string {
			if nameOrID == "tftest-other" {
				return "40cdc6e8efd8cb009b33bb862195b72419c9c90cae2bcd42b01be61290898ccb"
			}
			return ""
		},
	}
	defaultNetwork := map[string]*network.EndpointSettings{"podman": {NetworkID: "podman"}}
	userNetwork := map[string]*network.EndpointSettings{"tftest-net": {NetworkID: "tftest-net"}}

	tests := []struct {
		name       string
		configured string
		reported   string
		networks   map[string]*network.EndpointSettings
		want       string
	}{
		{name: "import", configured: "", reported: "bridge", networks: defaultNetwork, want: "bridge"},
		{name: "bridge", configured: "bridge", reported: "bridge", networks: defaultNetwork, want: "bridge"},
		{name: "default", configured: "default", reported: "bridge", networks: defaultNetwork, want: "default"},
		{name: "host", configured: "host", reported: "host", want: "host"},
		{name: "host changed", configured: "host", reported: "bridge", networks: defaultNetwork, want: "bridge"},
		{name: "slirp4netns changed", configured: "slirp4netns", reported: "bridge", networks: defaultNetwork, want: "bridge"},
		{name: "bridge changed", configured: "bridge", reported: "slirp4netns", want: "slirp4netns"},
		{name: "slirp4netns", configured: "slirp4netns", reported: "slirp4netns", want: "slirp4netns"},
		{name: "slirp4netns with options", configured: "slirp4netns:mtu=1400,cidr=10.0.3.0/24", reported: "slirp4netns", want: "slirp4netns:mtu=1400,cidr=10.0.3.0/24"},
		{name: "slirp4netns with options changed", configured: "slirp4netns:mtu=1400", reported: "pasta", want: "pasta"},
		{name: "pasta with options", configured: "pasta:--mtu,1400", reported: "pasta", want: "pasta:--mtu,1400"},
		{name: "pasta with options changed", configured: "pasta:--mtu,1400", reported: "bridge", networks: defaultNetwork, want: "bridge"},
		{name: "a network named like a mode", configured: "pastanet", reported: "pasta", want: "pasta"},
		{name: "private of a rootful container", configured: "private", reported: "bridge", networks: defaultNetwork, want: "private"},
		{name: "private of a rootless container", configured: "private", reported: "slirp4netns", want: "private"},
		{name: "private of a rootless container with pasta", configured: "private", reported: "pasta", want: "private"},
		{name: "private changed", configured: "private", reported: "host", want: "host"},
		{name: "network name", configured: "tftest-net", reported: "bridge", networks: userNetwork, want: "tftest-net"},
		{name: "network ID", configured: "9f3ac1a2b4c5", reported: "bridge", networks: userNetwork, want: "9f3ac1a2b4c5"},
		{name: "another network", configured: "tftest-net", reported: "bridge", networks: defaultNetwork, want: "bridge"},
		{name: "unknown network", configured: "tftest-gone", reported: "bridge", networks: userNetwork, want: "bridge"},
		{name: "container name", configured: "container:tftest-other", reported: "container:40cdc6e8efd8cb009b33bb862195b72419c9c90cae2bcd42b01be61290898ccb", want: "container:tftest-other"},
		{name: "another container", configured: "container:tftest-gone", reported: "container:40cdc6e8efd8cb009b33bb862195b72419c9c90cae2bcd42b01be61290898ccb", want: "container:40cdc6e8efd8cb009b33bb862195b72419c9c90cae2bcd42b01be61290898ccb"},
		{name: "container changed", configured: "container:tftest-other", reported: "bridge", networks: defaultNetwork, want: "bridge"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := podmanContainerNetworkMode(test.configured, test.reported, test.networks, lookups); got != test.want {
				t.Fatalf("expected %q, got %q", test.want, got)
			}
		})
	}

	// without lookups only the reported networks are compared
	if got := podmanContainerNetworkMode("9f3ac1a2b4c5", "bridge", userNetwork, podmanContainerLookups{}); got != "bridge" {
		t.Fatalf("expected the reported network mode without lookups, got %q", got)
	}
}

func TestPodmanContainerCreateWarnings(t *testing.T) {
	d := testContainerResourceData(t, map[string]interface{}{
		"domainname": "example.org",
		"ulimit": []interface{}{
			map[string]interface{}{"name": "nofile", "soft": 2000, "hard": 4000},
		},
		"cgroupns_mode": "host",
	})

	diags := podmanContainerCreateWarnings(d, podmanDefaultContainer(), "private")
	if len(diags) != 1 || diags[0].Severity != diag.Warning {
		t.Fatalf("expected one warning, got %#v", diags)
	}
	if want := `Podman did not apply the following settings of the container 'tf-test': domainname, ulimit "nofile", cgroupns_mode (the container has the mode 'private')`; diags[0].Detail != want {
		t.Fatalf("expected the detail %q, got %q", want, diags[0].Detail)
	}

	applied := podmanDefaultContainer()
	applied.Config.Domainname = "example.org"
	applied.HostConfig.Ulimits = []*units.Ulimit{{Name: "RLIMIT_NOFILE", Soft: 2000, Hard: 4000}} //nolint:staticcheck
	if diags := podmanContainerCreateWarnings(d, applied, "host"); len(diags) != 0 {
		t.Fatalf("expected no warnings, got %#v", diags)
	}
	// the mode of the cgroup namespace could not be read
	if diags := podmanContainerCreateWarnings(d, applied, ""); len(diags) != 0 {
		t.Fatalf("expected no warnings for an unknown cgroup namespace mode, got %#v", diags)
	}

	if diags := podmanContainerCreateWarnings(testContainerResourceData(t, map[string]interface{}{}), podmanDefaultContainer(), "private"); len(diags) != 0 {
		t.Fatalf("expected no warnings for a default container, got %#v", diags)
	}
}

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

func TestPodmanContainerForState_deviceRequests(t *testing.T) {
	configured := map[string]interface{}{
		"device_requests": []interface{}{
			map[string]interface{}{
				"driver":     "cdi",
				"device_ids": []interface{}{"vendor.com/device=one"},
				"options":    map[string]interface{}{"key": "value"},
			},
		},
	}
	expected := []container.DeviceRequest{
		{Driver: "cdi", DeviceIDs: []string{"vendor.com/device=one"}, Capabilities: [][]string{{}}, Options: map[string]string{"key": "value"}},
	}

	// Podman does not report the device requests of a container
	c := podmanContainerForState(testContainerResourceData(t, configured), podmanDefaultContainer(), podmanContainerLookups{})
	if !reflect.DeepEqual(c.HostConfig.DeviceRequests, expected) {
		t.Fatalf("expected the configured device requests %#v, got %#v", expected, c.HostConfig.DeviceRequests)
	}

	reported := podmanDefaultContainer()
	reported.HostConfig.DeviceRequests = []container.DeviceRequest{{Driver: "cdi", DeviceIDs: []string{"vendor.com/device=two"}}} //nolint:staticcheck
	c = podmanContainerForState(testContainerResourceData(t, configured), reported, podmanContainerLookups{})
	if !reflect.DeepEqual(c.HostConfig.DeviceRequests, reported.HostConfig.DeviceRequests) {
		t.Fatalf("expected the reported device requests, got %#v", c.HostConfig.DeviceRequests)
	}

	c = podmanContainerForState(testContainerResourceData(t, map[string]interface{}{}), podmanDefaultContainer(), podmanContainerLookups{})
	if len(c.HostConfig.DeviceRequests) != 0 {
		t.Fatalf("expected no device requests for a container without any, got %#v", c.HostConfig.DeviceRequests)
	}
}

func TestPodmanContainerUnsupportedSetting(t *testing.T) {
	crun := func() string { return "crun" }
	unknown := func() string { return "" }

	tests := []struct {
		name           string
		gpus           string
		deviceRequests int
		runtime        string
		podmanVersion  string
		defaultRuntime func() string
		wantError      string
	}{
		{name: "nothing configured", podmanVersion: "4.9.3", defaultRuntime: crun},
		{
			name: "gpus", gpus: "all", podmanVersion: "5.7.0", defaultRuntime: crun,
			wantError: "`gpus = \"all\"` of docker_container is not supported when the provider is connected to Podman: " + podmanNoGPURequestsReason,
		},
		{
			name: "device requests on Podman 4", deviceRequests: 1, podmanVersion: "4.9.3", defaultRuntime: crun,
			wantError: "`device_requests` of docker_container is not supported when the provider is connected to Podman: the Docker compatible API of Podman 4.9.3 " +
				"ignores device requests, the container would be started without the devices. Device requests need Podman 5 or newer",
		},
		{name: "device requests on Podman 5", deviceRequests: 1, podmanVersion: "5.7.0", defaultRuntime: crun},
		{name: "device requests on an unknown version", deviceRequests: 1, podmanVersion: "", defaultRuntime: crun},
		{name: "the default runtime", runtime: "crun", podmanVersion: "4.9.3", defaultRuntime: crun},
		{name: "the runtime as Podman reports it", runtime: "oci", podmanVersion: "4.9.3", defaultRuntime: func() string { t.Fatal("unexpected lookup of the default runtime"); return "" }},
		{name: "no runtime", podmanVersion: "4.9.3", defaultRuntime: func() string { t.Fatal("unexpected lookup of the default runtime"); return "" }},
		{
			name: "another runtime", runtime: "runsc", podmanVersion: "5.7.0", defaultRuntime: crun,
			wantError: "`runtime = \"runsc\"` of docker_container is not supported when the provider is connected to Podman: the Docker compatible API of Podman " +
				"cannot select the OCI runtime of a container, every container is run by the default runtime 'crun' of the engine",
		},
		{name: "another runtime, unknown default runtime", runtime: "runsc", podmanVersion: "5.7.0", defaultRuntime: unknown},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := podmanContainerUnsupportedSetting(test.gpus, test.deviceRequests, test.runtime, test.podmanVersion, test.defaultRuntime)
			switch {
			case test.wantError == "" && err != nil:
				t.Fatalf("expected no error, got %q", err)
			case test.wantError != "" && (err == nil || err.Error() != test.wantError):
				t.Fatalf("expected the error %q, got %v", test.wantError, err)
			}
		})
	}
}

func TestPodmanContainerUnsupportedHealthcheckSetting(t *testing.T) {
	tests := []struct {
		name        string
		healthcheck []interface{}
		wantError   string
	}{
		{name: "no healthcheck"},
		{name: "healthcheck without a start interval", healthcheck: []interface{}{map[string]interface{}{"interval": "30s", "start_period": "10s"}}},
		{name: "default start interval", healthcheck: []interface{}{map[string]interface{}{"interval": "30s", "start_interval": "0s"}}},
		{name: "start interval which is not a duration", healthcheck: []interface{}{map[string]interface{}{"start_interval": "soon"}}},
		{
			name:        "start interval",
			healthcheck: []interface{}{map[string]interface{}{"interval": "30s", "start_period": "10s", "start_interval": "5s"}},
			wantError: "`start_interval = \"5s\"` of the `healthcheck` of docker_container is not supported when the provider is connected to Podman: " +
				podmanNoHealthcheckStartIntervalReason,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := podmanContainerUnsupportedHealthcheckSetting(test.healthcheck)
			switch {
			case test.wantError == "" && err != nil:
				t.Fatalf("expected no error, got %q", err)
			case test.wantError != "" && (err == nil || err.Error() != test.wantError):
				t.Fatalf("expected the error %q, got %v", test.wantError, err)
			}
		})
	}
}

func TestPodmanContainerUnsupportedNetworkSetting(t *testing.T) {
	stringSet := func(values ...interface{}) *schema.Set {
		return schema.NewSet(schema.HashString, values)
	}
	unsupported := func(setting string) string {
		return "`" + setting + "` of `networks_advanced` of docker_container is not supported when the provider is connected to Podman: " + podmanNoEndpointSettingReason
	}

	tests := []struct {
		name      string
		networks  []interface{}
		wantError string
	}{
		{name: "no networks"},
		{
			name: "settings Podman applies",
			networks: []interface{}{map[string]interface{}{
				"name": "tf-test", "aliases": stringSet("tf-alias"), "ipv4_address": "10.0.1.10", "ipv6_address": "fd00::10", "mac_address": "02:42:0a:00:01:0a",
				"link_local_ips": stringSet(), "driver_opts": stringSet(), "gw_priority": 0,
			}},
		},
		{
			name:      "link-local addresses",
			networks:  []interface{}{map[string]interface{}{"name": "tf-test"}, map[string]interface{}{"name": "tf-other", "link_local_ips": stringSet("169.254.10.10")}},
			wantError: unsupported("link_local_ips"),
		},
		{name: "driver options", networks: []interface{}{map[string]interface{}{"name": "tf-test", "driver_opts": stringSet("com.docker.network.endpoint.ifname=eth9")}}, wantError: unsupported("driver_opts")},
		{name: "gateway priority", networks: []interface{}{map[string]interface{}{"name": "tf-test", "gw_priority": 5}}, wantError: unsupported("gw_priority")},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := podmanContainerUnsupportedNetworkSetting(test.networks)
			switch {
			case test.wantError == "" && err != nil:
				t.Fatalf("expected no error, got %q", err)
			case test.wantError != "" && (err == nil || err.Error() != test.wantError):
				t.Fatalf("expected the error %q, got %v", test.wantError, err)
			}
		})
	}
}

func TestPodmanContainerUnsupportedMountSetting(t *testing.T) {
	volumeMount := func(volumeOptions *mount.VolumeOptions) []mount.Mount {
		return []mount.Mount{
			{Type: mount.TypeBind, Source: "/srv", Target: "/srv", BindOptions: &mount.BindOptions{Propagation: mount.PropagationRSlave}},
			{Type: mount.TypeVolume, Source: "tf-test", Target: "/data", VolumeOptions: volumeOptions},
		}
	}
	unsupported := func(setting string) string {
		return "`" + setting + "` of the `volume_options` of the mount '/data' of docker_container is not supported when the provider is connected to Podman: " + podmanNoVolumeOptionsReason
	}

	tests := []struct {
		name      string
		mounts    []mount.Mount
		wantError string
	}{
		{name: "no mounts"},
		{name: "no volume options", mounts: volumeMount(nil)},
		{name: "empty volume options", mounts: volumeMount(&mount.VolumeOptions{DriverConfig: &mount.Driver{}})},
		{name: "the driver of Podman", mounts: volumeMount(&mount.VolumeOptions{DriverConfig: &mount.Driver{Name: "local"}})},
		{name: "no_copy", mounts: volumeMount(&mount.VolumeOptions{NoCopy: true}), wantError: unsupported("no_copy")},
		{name: "labels", mounts: volumeMount(&mount.VolumeOptions{Labels: map[string]string{"foo": "bar"}}), wantError: unsupported("labels")},
		{name: "another driver", mounts: volumeMount(&mount.VolumeOptions{DriverConfig: &mount.Driver{Name: "nfs"}}), wantError: unsupported("driver_name")},
		{
			name:      "driver options",
			mounts:    volumeMount(&mount.VolumeOptions{DriverConfig: &mount.Driver{Name: "local", Options: map[string]string{"type": "tmpfs"}}}),
			wantError: unsupported("driver_options"),
		},
		{name: "subpath", mounts: volumeMount(&mount.VolumeOptions{Subpath: "sub"}), wantError: unsupported("subpath")},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := podmanContainerUnsupportedMountSetting(test.mounts)
			switch {
			case test.wantError == "" && err != nil:
				t.Fatalf("expected no error, got %q", err)
			case test.wantError != "" && (err == nil || err.Error() != test.wantError):
				t.Fatalf("expected the error %q, got %v", test.wantError, err)
			}
		})
	}
}

func TestPodmanContainerUnsupportedPlannedMountSetting(t *testing.T) {
	unsupported := func(setting string) string {
		return "`" + setting + "` of the `volume_options` of the mount '/data' of docker_container is not supported when the provider is connected to Podman: " + podmanNoVolumeOptionsReason
	}
	planned := func(volumeOptions map[string]interface{}) map[string]interface{} {
		values := map[string]interface{}{
			"mounts.#":                         1,
			"mounts.2635620190.target":         "/data",
			"mounts.2635620190.type":           "volume",
			"mounts.2635620190.source":         "tf-test",
			"mounts.2635620190.read_only":      false,
			"mounts.2635620190.bind_options.#": 0,
		}
		for key, value := range volumeOptions {
			values["mounts.2635620190.volume_options."+key] = value
		}

		return values
	}

	tests := []struct {
		name      string
		values    map[string]interface{}
		wantError string
	}{
		{name: "no mounts", values: map[string]interface{}{}},
		{name: "no volume options", values: planned(map[string]interface{}{"#": 0})},
		{
			name: "settings Podman applies anyway",
			values: planned(map[string]interface{}{
				"#": 1, "0.no_copy": false, "0.driver_name": "local", "0.subpath": "", "0.labels.#": 0, "0.driver_options.%": 0,
			}),
		},
		{name: "no_copy", values: planned(map[string]interface{}{"#": 1, "0.no_copy": true}), wantError: unsupported("no_copy")},
		{
			name:      "labels",
			values:    planned(map[string]interface{}{"#": 1, "0.labels.#": 1, "0.labels.1217417766.label": "foo", "0.labels.1217417766.value": "bar"}),
			wantError: unsupported("labels"),
		},
		{name: "another driver", values: planned(map[string]interface{}{"#": 1, "0.driver_name": "nfs"}), wantError: unsupported("driver_name")},
		{name: "driver options", values: planned(map[string]interface{}{"#": 1, "0.driver_options.%": 1, "0.driver_options.type": "tmpfs"}), wantError: unsupported("driver_options")},
		{name: "subpath", values: planned(map[string]interface{}{"#": 1, "0.subpath": "sub"}), wantError: unsupported("subpath")},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			keys := make([]string, 0, len(test.values))
			for key := range test.values {
				keys = append(keys, key)
			}
			err := podmanContainerUnsupportedPlannedMountSetting(keys, func(key string) interface{} { return test.values[key] })
			switch {
			case test.wantError == "" && err != nil:
				t.Fatalf("expected no error, got %q", err)
			case test.wantError != "" && (err == nil || err.Error() != test.wantError):
				t.Fatalf("expected the error %q, got %v", test.wantError, err)
			}
		})
	}
}

func TestResourceDockerContainerCustomizeDiff_unsupportedOnPodman(t *testing.T) {
	ctx := context.Background()
	containerResource := resourceDockerContainer()
	engineInfo := func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/info") {
			_, _ = w.Write([]byte(`{"DefaultRuntime":"crun","Runtimes":{"crun":{"path":"/usr/bin/crun"},"runsc":{"path":"/usr/bin/runsc"}}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}
	podman := func(t *testing.T) *ProviderConfig {
		return newFakeEngineAPI(t, "1.41", podmanVersionResponse, engineInfo).providerConfig()
	}
	docker := func(t *testing.T) *ProviderConfig {
		return newFakeEngineAPI(t, "1.48", dockerVersionResponse, engineInfo).providerConfig()
	}

	tests := []struct {
		name      string
		meta      func(t *testing.T) *ProviderConfig
		config    map[string]interface{}
		wantError string
	}{
		{name: "gpus on Podman", meta: podman, config: map[string]interface{}{"gpus": "all"}, wantError: "`gpus = \"all\"` of docker_container is not supported when the provider is connected to Podman"},
		{name: "gpus on Docker", meta: docker, config: map[string]interface{}{"gpus": "all"}},
		{
			name: "device requests on Podman 4", meta: podman,
			config:    map[string]interface{}{"device_requests": []interface{}{map[string]interface{}{"device_ids": []interface{}{"vendor.com/device=one"}}}},
			wantError: "`device_requests` of docker_container is not supported when the provider is connected to Podman",
		},
		{
			name: "device requests on Docker", meta: docker,
			config: map[string]interface{}{"device_requests": []interface{}{map[string]interface{}{"device_ids": []interface{}{"vendor.com/device=one"}}}},
		},
		{name: "another runtime on Podman", meta: podman, config: map[string]interface{}{"runtime": "runsc"}, wantError: "every container is run by the default runtime 'crun' of the engine"},
		{name: "the default runtime on Podman", meta: podman, config: map[string]interface{}{"runtime": "crun"}},
		{name: "another runtime on Docker", meta: docker, config: map[string]interface{}{"runtime": "runsc"}},
		{
			name: "link-local addresses of a network on Podman", meta: podman,
			config:    map[string]interface{}{"networks_advanced": []interface{}{map[string]interface{}{"name": "tf-test", "link_local_ips": []interface{}{"169.254.10.10"}}}},
			wantError: "`link_local_ips` of `networks_advanced` of docker_container is not supported when the provider is connected to Podman",
		},
		{
			name: "link-local addresses of a network on Docker", meta: docker,
			config: map[string]interface{}{"networks_advanced": []interface{}{map[string]interface{}{"name": "tf-test", "link_local_ips": []interface{}{"169.254.10.10"}}}},
		},
		{
			name: "a network with aliases and addresses on Podman", meta: podman,
			config: map[string]interface{}{"networks_advanced": []interface{}{map[string]interface{}{"name": "tf-test", "aliases": []interface{}{"tf-alias"}, "ipv4_address": "10.0.1.10"}}},
		},
		{
			name: "volume options of a mount on Podman", meta: podman,
			config: map[string]interface{}{"mounts": []interface{}{map[string]interface{}{
				"target": "/data", "type": "volume", "source": "tf-test", "volume_options": []interface{}{map[string]interface{}{"no_copy": true}},
			}}},
			wantError: "`no_copy` of the `volume_options` of the mount '/data' of docker_container is not supported when the provider is connected to Podman",
		},
		{
			name: "volume options of a mount on Docker", meta: docker,
			config: map[string]interface{}{"mounts": []interface{}{map[string]interface{}{
				"target": "/data", "type": "volume", "source": "tf-test", "volume_options": []interface{}{map[string]interface{}{"no_copy": true}},
			}}},
		},
		{
			name: "a mount without volume options on Podman", meta: podman,
			config: map[string]interface{}{"mounts": []interface{}{map[string]interface{}{"target": "/data", "type": "volume", "source": "tf-test"}}},
		},
		{name: "a plain container on Podman", meta: podman, config: map[string]interface{}{}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			test.config["name"] = "tf-test"
			test.config["image"] = "busybox:1.35.0"
			_, err := containerResource.Diff(ctx, nil, terraform.NewResourceConfigRaw(test.config), test.meta(t))
			switch {
			case test.wantError == "" && err != nil:
				t.Fatalf("expected the plan to pass, got %q", err)
			case test.wantError != "" && (err == nil || !strings.Contains(err.Error(), test.wantError)):
				t.Fatalf("expected the plan to fail with %q, got %v", test.wantError, err)
			}
		})
	}
}

// TestResourceDockerContainerCustomizeDiff_throttleDevices checks that the change of a block of the
// device limits replaces the container on Podman: the number of blocks stays the same, so only
// the attributes of the block show the change.
func TestResourceDockerContainerCustomizeDiff_throttleDevices(t *testing.T) {
	ctx := context.Background()
	containerResource := resourceDockerContainer()

	for _, attribute := range []string{"device_read_bps", "device_read_iops", "device_write_bps", "device_write_iops"} {
		throttleDevice := func(rate int) map[string]interface{} {
			return map[string]interface{}{"path": "/dev/vda", "rate": rate}
		}
		hashThrottleDevice := schema.HashResource(containerResource.Schema[attribute].Elem.(*schema.Resource))
		hash := hashThrottleDevice(throttleDevice(1048576))
		state := &terraform.InstanceState{
			ID: "ca57135ed024889f6237ebf5b3331c1e4b8316225f5efb4d09c4fdb262c53641",
			Attributes: map[string]string{
				"id":             "ca57135ed024889f6237ebf5b3331c1e4b8316225f5efb4d09c4fdb262c53641",
				"name":           "tf-test",
				"image":          "busybox:1.35.0",
				"restart":        "no",
				"network_mode":   "bridge",
				attribute + ".#": "1",
				fmt.Sprintf("%s.%d.path", attribute, hash): "/dev/vda",
				fmt.Sprintf("%s.%d.rate", attribute, hash): "1048576",
			},
		}

		tests := []struct {
			name            string
			meta            func(t *testing.T) *ProviderConfig
			rate            int
			wantReplacement bool
		}{
			{name: "Podman without the update endpoint", meta: func(t *testing.T) *ProviderConfig { return newFakePodmanEngine(t).providerConfig(false) }, rate: 2097152, wantReplacement: true},
			{name: "Podman without the update endpoint, nothing to update", meta: func(t *testing.T) *ProviderConfig { return newFakePodmanEngine(t).providerConfig(false) }, rate: 1048576},
			// the update endpoint of Podman 5 accepts the device limits without applying them
			{name: "Podman with the update endpoint", meta: func(t *testing.T) *ProviderConfig {
				return newFakeEngine(t, "1.41", "Libpod/5.7.0 (linux)", strings.ReplaceAll(podmanVersionResponse, "4.9.3", "5.7.0")).providerConfig(false)
			}, rate: 2097152, wantReplacement: true},
			{name: "Docker", meta: func(t *testing.T) *ProviderConfig { return newFakeDockerEngine(t).providerConfig(false) }, rate: 2097152},
		}

		for _, test := range tests {
			t.Run(attribute+"/"+test.name, func(t *testing.T) {
				config := terraform.NewResourceConfigRaw(map[string]interface{}{
					"name": "tf-test", "image": "busybox:1.35.0", attribute: []interface{}{throttleDevice(test.rate)},
				})
				diff, err := containerResource.Diff(ctx, state, config, test.meta(t))
				if err != nil {
					t.Fatalf("failed to diff the container: %s", err)
				}
				rateKey := fmt.Sprintf("%s.%d.rate", attribute, hashThrottleDevice(throttleDevice(test.rate)))
				if diff == nil || diff.Attributes[rateKey] == nil {
					t.Fatalf("expected a diff with the attribute %s, got %#v", rateKey, diff)
				}
				if got := diff.Attributes[rateKey].RequiresNew; got != test.wantReplacement {
					t.Fatalf("expected the replacement of the container for the attribute %s to be %t, got %t", rateKey, test.wantReplacement, got)
				}
			})
		}
	}
}

func TestPodmanContainerHealthcheck(t *testing.T) {
	// what Podman reports for a healthcheck which only has a test
	podmanDefaults := container.HealthConfig{Test: []string{"CMD", "true"}, Interval: 30 * time.Second, Timeout: 30 * time.Second, Retries: 3}

	tests := []struct {
		name       string
		configured map[string]interface{}
		reported   container.HealthConfig
		want       container.HealthConfig
	}{
		{
			name:       "settings which are left at zero keep the zero",
			configured: map[string]interface{}{"interval": "0s", "timeout": "0s", "start_period": "0s", "start_interval": "0s", "retries": 0},
			reported:   podmanDefaults,
			want:       container.HealthConfig{Test: []string{"CMD", "true"}},
		},
		{
			name:       "configured settings are reported by the engine",
			configured: map[string]interface{}{"interval": "40s", "timeout": "5s", "start_period": "2s", "start_interval": "1s", "retries": 4},
			reported:   container.HealthConfig{Test: []string{"CMD", "true"}, Interval: 40 * time.Second, Timeout: 5 * time.Second, StartPeriod: 2 * time.Second, StartInterval: time.Second, Retries: 4},
			want:       container.HealthConfig{Test: []string{"CMD", "true"}, Interval: 40 * time.Second, Timeout: 5 * time.Second, StartPeriod: 2 * time.Second, StartInterval: time.Second, Retries: 4},
		},
		{
			name:       "a configured setting which differs is a drift",
			configured: map[string]interface{}{"interval": "40s", "timeout": "0s", "start_period": "0s", "start_interval": "0s", "retries": 4},
			reported:   container.HealthConfig{Test: []string{"CMD", "false"}, Interval: time.Minute, Timeout: 30 * time.Second, Retries: 5},
			want:       container.HealthConfig{Test: []string{"CMD", "false"}, Interval: time.Minute, Retries: 5},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := podmanContainerHealthcheck(test.configured, test.reported); !reflect.DeepEqual(*got, test.want) {
				t.Fatalf("expected the healthcheck %#v, got %#v", test.want, *got)
			}
		})
	}

	// the healthcheck of the state is used as a whole
	d := testContainerResourceData(t, map[string]interface{}{
		"healthcheck": []interface{}{map[string]interface{}{"test": []interface{}{"CMD", "true"}, "interval": "40s"}},
	})
	reported := podmanDefaultContainer()
	reported.Config.Healthcheck = &container.HealthConfig{Test: []string{"CMD", "true"}, Interval: 40 * time.Second, Timeout: 30 * time.Second, Retries: 3}
	c := podmanContainerForState(d, reported, podmanContainerLookups{})
	if want := (container.HealthConfig{Test: []string{"CMD", "true"}, Interval: 40 * time.Second}); !reflect.DeepEqual(*c.Config.Healthcheck, want) {
		t.Fatalf("expected the healthcheck %#v, got %#v", want, *c.Config.Healthcheck)
	}
	if reported.Config.Healthcheck.Timeout != 30*time.Second {
		t.Fatal("expected the inspected container not to be modified")
	}

	// a container without a configured healthcheck reports the one of its image
	c = podmanContainerForState(testContainerResourceData(t, map[string]interface{}{}), reported, podmanContainerLookups{})
	if !reflect.DeepEqual(c.Config.Healthcheck, reported.Config.Healthcheck) {
		t.Fatalf("expected the reported healthcheck, got %#v", c.Config.Healthcheck)
	}
}

func TestPodmanContainerUsernsMode(t *testing.T) {
	tests := []struct {
		configured string
		reported   string
		want       string
	}{
		{configured: "", reported: "", want: ""},
		// the mode of an imported container, or the default of a rootless Podman
		{configured: "", reported: "private", want: "private"},
		{configured: "host", reported: "", want: "host"},
		{configured: "keep-id", reported: "private", want: "keep-id"},
		{configured: "keep-id:uid=200,gid=210", reported: "private", want: "keep-id:uid=200,gid=210"},
		{configured: "auto", reported: "private", want: "auto"},
		{configured: "nomap", reported: "private", want: "nomap"},
		{configured: "private", reported: "private", want: "private"},
		{configured: "keep-id", reported: "", want: "keep-id"},
		// the container has a user namespace of its own although the one of the host was asked for
		{configured: "host", reported: "private", want: "private"},
		{configured: "keep-id", reported: "host", want: "host"},
	}

	for _, test := range tests {
		if got := podmanContainerUsernsMode(test.configured, test.reported); got != test.want {
			t.Errorf("expected the mode %q for the configured mode %q and the reported mode %q, got %q", test.want, test.configured, test.reported, got)
		}
	}

	d := testContainerResourceData(t, map[string]interface{}{"userns_mode": "keep-id"})
	reported := podmanDefaultContainer()
	reported.HostConfig.UsernsMode = "private" //nolint:staticcheck
	if c := podmanContainerForState(d, reported, podmanContainerLookups{}); c.HostConfig.UsernsMode != "keep-id" {
		t.Fatalf("expected the configured user namespace mode 'keep-id', got '%s'", c.HostConfig.UsernsMode)
	}
}

func TestPodmanContainerForState_logDriver(t *testing.T) {
	tests := []struct {
		configured string
		reported   string
		want       string
	}{
		// Podman reports its own file log driver under the name of the one of Docker
		{configured: "k8s-file", reported: "json-file", want: "k8s-file"},
		{configured: "k8s-file", reported: "k8s-file", want: "k8s-file"},
		{configured: "json-file", reported: "json-file", want: "json-file"},
		{configured: "k8s-file", reported: "journald", want: "journald"},
		{configured: "journald", reported: "json-file", want: "json-file"},
		{configured: "", reported: "json-file", want: "json-file"},
	}

	for _, test := range tests {
		raw := map[string]interface{}{}
		if test.configured != "" {
			raw["log_driver"] = test.configured
		}
		reported := podmanDefaultContainer()
		reported.HostConfig.LogConfig.Type = test.reported
		if c := podmanContainerForState(testContainerResourceData(t, raw), reported, podmanContainerLookups{}); c.HostConfig.LogConfig.Type != test.want {
			t.Errorf("expected the log driver %q for the configured driver %q and the reported driver %q, got %q", test.want, test.configured, test.reported, c.HostConfig.LogConfig.Type)
		}
	}
}

// TestResourceDockerContainerCustomizeDiff_removedLimits checks that a container is replaced if a
// limit is removed: the engines do not reset a limit when a container is updated.
func TestResourceDockerContainerCustomizeDiff_removedLimits(t *testing.T) {
	ctx := context.Background()
	containerResource := resourceDockerContainer()
	throttleDeviceHash := schema.HashResource(containerResource.Schema["device_read_bps"].Elem.(*schema.Resource))(map[string]interface{}{"path": "/dev/vda", "rate": 1048576})

	state := &terraform.InstanceState{
		ID: "ca57135ed024889f6237ebf5b3331c1e4b8316225f5efb4d09c4fdb262c53641",
		Attributes: map[string]string{
			"id":                 "ca57135ed024889f6237ebf5b3331c1e4b8316225f5efb4d09c4fdb262c53641",
			"name":               "tf-test",
			"image":              "busybox:1.35.0",
			"restart":            "no",
			"network_mode":       "bridge",
			"memory":             "256",
			"memory_reservation": "128",
			"cpu_shares":         "512",
			"cpu_set":            "0-1",
			"device_read_bps.#":  "1",
			fmt.Sprintf("device_read_bps.%d.path", throttleDeviceHash): "/dev/vda",
			fmt.Sprintf("device_read_bps.%d.rate", throttleDeviceHash): "1048576",
		},
	}
	configured := func(without string, changed map[string]interface{}) map[string]interface{} {
		config := map[string]interface{}{
			"name": "tf-test", "image": "busybox:1.35.0", "memory": 256, "memory_reservation": 128, "cpu_shares": 512, "cpu_set": "0-1",
			"device_read_bps": []interface{}{map[string]interface{}{"path": "/dev/vda", "rate": 1048576}},
		}
		delete(config, without)
		for key, value := range changed {
			config[key] = value
		}
		return config
	}
	// Podman 5 and Docker update a container in place
	engines := map[string]func(t *testing.T) *ProviderConfig{
		"Docker": func(t *testing.T) *ProviderConfig { return newFakeDockerEngine(t).providerConfig(false) },
		"Podman 5": func(t *testing.T) *ProviderConfig {
			return newFakeEngine(t, "1.41", "Libpod/5.7.0 (linux)", strings.ReplaceAll(podmanVersionResponse, "4.9.3", "5.7.0")).providerConfig(false)
		},
	}

	for engine, meta := range engines {
		for attribute, diffKey := range map[string]string{
			"memory": "memory", "memory_reservation": "memory_reservation", "cpu_shares": "cpu_shares", "cpu_set": "cpu_set", "device_read_bps": "device_read_bps.#",
		} {
			t.Run(engine+"/"+attribute+" removed", func(t *testing.T) {
				diff, err := containerResource.Diff(ctx, state, terraform.NewResourceConfigRaw(configured(attribute, nil)), meta(t))
				if err != nil {
					t.Fatalf("failed to diff the container: %s", err)
				}
				if diff == nil || diff.Attributes[diffKey] == nil || !diff.Attributes[diffKey].RequiresNew {
					t.Fatalf("expected the removal of %s to replace the container, got %#v", attribute, diff)
				}
			})
		}

		t.Run(engine+"/limits changed", func(t *testing.T) {
			diff, err := containerResource.Diff(ctx, state, terraform.NewResourceConfigRaw(configured("", map[string]interface{}{"memory": 512, "cpu_shares": 256, "cpu_set": "0"})), meta(t))
			if err != nil {
				t.Fatalf("failed to diff the container: %s", err)
			}
			for _, attribute := range []string{"memory", "cpu_shares", "cpu_set"} {
				if diff == nil || diff.Attributes[attribute] == nil || diff.Attributes[attribute].RequiresNew {
					t.Fatalf("expected the change of %s to update the container in place, got %#v", attribute, diff)
				}
			}
		})
	}
}

func TestUploadCopyUIDGID(t *testing.T) {
	tests := []struct {
		name   string
		owner  string
		group  string
		podman bool
		want   bool
	}{
		{name: "no owner on Docker"},
		{name: "an owner on Docker", owner: "1000", want: true},
		{name: "a group on Docker", group: "users", want: true},
		{name: "no owner on Podman", podman: true},
		// Podman keeps the owner of the archive without the option
		{name: "an owner on Podman", owner: "1000", podman: true},
		{name: "an owner and a group on Podman", owner: "1000", group: "users", podman: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := uploadCopyUIDGID(test.owner, test.group, test.podman); got != test.want {
				t.Fatalf("expected %t, got %t", test.want, got)
			}
		})
	}
}
