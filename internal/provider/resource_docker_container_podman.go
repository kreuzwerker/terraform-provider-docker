package provider

import (
	"context"
	"fmt"
	"log"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/go-units"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// podmanGenericRuntime is what Podman reports as the runtime of every container, no matter
// which OCI runtime (crun, runc, ...) runs it.
const podmanGenericRuntime = "oci"

const (
	// podmanFileLogDriver is the log driver of Podman which writes the log of a container to a file.
	podmanFileLogDriver = "k8s-file"
	// dockerFileLogDriver is the name of the equivalent log driver of Docker. The Docker-compatible
	// API of Podman accepts both names and reports this one for both.
	dockerFileLogDriver = "json-file"
)

// podmanFirstVersionWithContainerUpdate is the first major version of Podman which
// implements the endpoint to update the resources and the restart policy of a container.
const podmanFirstVersionWithContainerUpdate = 5

// podmanFirstVersionWithDeviceRequests is the first major version of Podman whose Docker-compatible
// API applies the device requests of a container. Older versions accept and ignore them.
const podmanFirstVersionWithDeviceRequests = 5

const (
	// podmanNoGPURequestsReason is the reason why the 'gpus' attribute is unsupported on Podman.
	podmanNoGPURequestsReason = "the Docker compatible API of Podman ignores GPU requests, the container would be started without a GPU. Request the CDI devices of the GPUs with 'device_requests' instead, e.g. the device ID 'nvidia.com/gpu=all'"
	// podmanNoDeviceRequestsReason is the reason why device requests are unsupported on old versions of Podman.
	podmanNoDeviceRequestsReason = "the Docker compatible API of Podman %s ignores device requests, the container would be started without the devices. Device requests need Podman %d or newer"
	// podmanNoRuntimeSelectionReason is the reason why another runtime than the default one is unsupported on Podman.
	podmanNoRuntimeSelectionReason = "the Docker compatible API of Podman cannot select the OCI runtime of a container, every container is run by the default runtime '%s' of the engine"
	// podmanNoEndpointSettingReason is the reason why some settings of 'networks_advanced' are unsupported on Podman.
	podmanNoEndpointSettingReason = "the Docker compatible API of Podman ignores this setting when it connects a container to a network, the container would be connected without it"
	// podmanNoVolumeOptionsReason is the reason why the volume options of a mount are unsupported on Podman.
	podmanNoVolumeOptionsReason = "the Docker compatible API of Podman ignores the volume options of a mount, the volume would be mounted without them. Create the volume with a docker_volume resource to set its driver, driver options and labels"
	// podmanNoHealthcheckStartIntervalReason is the reason why the start interval of a healthcheck is unsupported on Podman.
	podmanNoHealthcheckStartIntervalReason = "the Docker compatible API of Podman ignores the start interval of a healthcheck, the container would be checked every `interval` during its start period as well"
)

// podmanVolumeDriver is the only volume driver of Podman which needs no plugin. A mount
// which asks for it gets what it asks for, although Podman ignores the volume options.
const podmanVolumeDriver = "local"

// containerUpdatableAttributes are the attributes of a container which are changed in place
// with the update endpoint of the engine.
var containerUpdatableAttributes = []string{
	"restart", "max_retry_count", "cpu_shares", "memory", "memory_reservation", "cpu_set", "memory_swap",
	"device_read_bps", "device_read_iops", "device_write_bps", "device_write_iops",
}

// containerLimitsWithoutReset are the attributes of a container which are changed in place, but
// cannot be reset that way: the engines read a limit of zero in an update as "leave it as it is".
var containerLimitsWithoutReset = []string{
	"cpu_shares", "memory", "memory_reservation", "cpu_set",
	"device_read_bps", "device_read_iops", "device_write_bps", "device_write_iops",
}

// isUnsetContainerLimit returns true if the value of a limit of a container means that there is none.
func isUnsetContainerLimit(value interface{}) bool {
	switch v := value.(type) {
	case int:
		return v == 0
	case string:
		return v == ""
	case *schema.Set:
		return v == nil || v.Len() == 0
	}

	return value == nil
}

// forceNewForRemovedContainerLimits replaces a container if one of its limits is removed, as an
// update cannot remove it: the container would keep the limit, whatever the state says.
func forceNewForRemovedContainerLimits(d *schema.ResourceDiff) error {
	// only an existing container can be updated
	if d.Id() == "" {
		return nil
	}

	for _, attribute := range containerLimitsWithoutReset {
		if !d.HasChange(attribute) {
			continue
		}
		if oldValue, newValue := d.GetChange(attribute); isUnsetContainerLimit(oldValue) || !isUnsetContainerLimit(newValue) {
			continue
		}
		if err := d.ForceNew(attribute); err != nil {
			return fmt.Errorf("failed to force the replacement of the container for %s: %w", attribute, err)
		}
	}

	return nil
}

// podmanContainerLookups resolves the names of a configuration to what Podman reports instead of them.
// Each function returns an empty string if the name cannot be resolved.
type podmanContainerLookups struct {
	// networkName returns the name of the network with the given name or ID
	networkName func(nameOrID string) string
	// containerID returns the ID of the container with the given name or ID
	containerID func(nameOrID string) string
}

// newPodmanContainerLookups returns the lookups which query the engine.
func newPodmanContainerLookups(ctx context.Context, dockerClient *client.Client) podmanContainerLookups {
	return podmanContainerLookups{
		networkName: func(nameOrID string) string {
			inspected, err := dockerClient.NetworkInspect(ctx, nameOrID, network.InspectOptions{})
			if err != nil {
				log.Printf("[DEBUG] failed to inspect the network '%s': %s", nameOrID, err)
				return ""
			}
			return inspected.Name
		},
		containerID: func(nameOrID string) string {
			inspected, err := dockerClient.ContainerInspect(ctx, nameOrID)
			if err != nil {
				log.Printf("[DEBUG] failed to inspect the container '%s': %s", nameOrID, err)
				return ""
			}
			return inspected.ID
		},
	}
}

// podmanContainerForState returns the container as Docker would report it, for the settings the
// Docker-compatible API of Podman reports differently although they are as configured:
//
//   - 'domainname', 'log_opts', 'sysctls', 'storage_opts', 'device_cgroup_rules', 'device_requests'
//     and the permissions of 'devices' are not reported at all
//   - 'userns_mode' is reported as 'private' for every mode which gives the container a user
//     namespace of its own, and not at all otherwise
//   - 'runtime' is always reported as 'oci', the 'log_driver' 'k8s-file' as 'json-file'
//   - 'capabilities', 'security_opts' and 'ulimit' are reported in the spelling of Podman and together
//     with its defaults, 'memory_swap' is derived from 'memory'
//   - the settings of a 'healthcheck' which are left at zero are reported with the defaults of Podman
//   - 'network_mode' is reported as 'bridge' for every network
//   - 'mounts' are only reported as mount points and 'tmpfs' with the default options of Podman
//
// The configured value is only kept if what Podman reports does not contradict it. Everything
// else is the truth of the engine, so a real drift is still detected. The given container is not modified.
func podmanContainerForState(d *schema.ResourceData, c container.InspectResponse, lookups podmanContainerLookups) container.InspectResponse {
	if c.ContainerJSONBase == nil || c.HostConfig == nil || c.Config == nil { //nolint:staticcheck
		return c
	}

	base := *c.ContainerJSONBase
	hostConfig := *c.HostConfig
	config := *c.Config
	base.HostConfig = &hostConfig
	c.ContainerJSONBase = &base
	c.Config = &config

	if config.Domainname == "" {
		config.Domainname = d.Get("domainname").(string)
	}

	if configuredHealthchecks := d.Get("healthcheck").([]interface{}); len(configuredHealthchecks) > 0 && config.Healthcheck != nil {
		if configuredHealthcheck, ok := configuredHealthchecks[0].(map[string]interface{}); ok {
			config.Healthcheck = podmanContainerHealthcheck(configuredHealthcheck, *config.Healthcheck)
		}
	}

	if runtime := d.Get("runtime").(string); runtime != "" && hostConfig.Runtime == podmanGenericRuntime {
		hostConfig.Runtime = runtime
	}
	// 'k8s-file' is the log driver of Podman which writes the log to a file, like 'json-file' of Docker
	if d.Get("log_driver").(string) == podmanFileLogDriver && hostConfig.LogConfig.Type == dockerFileLogDriver {
		hostConfig.LogConfig.Type = podmanFileLogDriver
	}
	if logOpts := d.Get("log_opts").(map[string]interface{}); len(logOpts) > 0 && len(hostConfig.LogConfig.Config) == 0 {
		hostConfig.LogConfig.Config = mapTypeMapValsToString(logOpts)
	}
	if sysctls := d.Get("sysctls").(map[string]interface{}); len(sysctls) > 0 && len(hostConfig.Sysctls) == 0 {
		hostConfig.Sysctls = mapTypeMapValsToString(sysctls)
	}
	if storageOpts := d.Get("storage_opts").(map[string]interface{}); len(storageOpts) > 0 && len(hostConfig.StorageOpt) == 0 {
		hostConfig.StorageOpt = mapTypeMapValsToString(storageOpts)
	}
	if deviceCgroupRules := d.Get("device_cgroup_rules").(*schema.Set); deviceCgroupRules.Len() > 0 && len(hostConfig.DeviceCgroupRules) == 0 {
		hostConfig.DeviceCgroupRules = stringSetToStringSlice(deviceCgroupRules)
	}
	// the device requests are not reported at all, although Podman applies them
	if deviceRequests := d.Get("device_requests").(*schema.Set); deviceRequests.Len() > 0 && len(hostConfig.DeviceRequests) == 0 {
		hostConfig.DeviceRequests = deviceRequestsSetToDockerRequests(deviceRequests)
	}
	hostConfig.UsernsMode = container.UsernsMode(podmanContainerUsernsMode(d.Get("userns_mode").(string), string(hostConfig.UsernsMode)))

	// Podman derives the swap limit from the memory limit if none or an unlimited one is requested
	if memorySwap := d.Get("memory_swap").(int); memorySwap <= 0 && hostConfig.Memory > 0 && hostConfig.MemorySwap == 2*hostConfig.Memory {
		hostConfig.MemorySwap = int64(memorySwap)
	}

	if configuredSecurityOpts := stringSetToStringSlice(d.Get("security_opts").(*schema.Set)); len(configuredSecurityOpts) > 0 {
		hostConfig.SecurityOpt = podmanContainerSecurityOpts(configuredSecurityOpts, hostConfig.SecurityOpt, hostConfig.Privileged)
	}

	if configuredAdd, configuredDrop, ok := configuredContainerCapabilities(d); ok {
		hostConfig.CapAdd, hostConfig.CapDrop = podmanContainerCapabilities(configuredAdd, configuredDrop, hostConfig.CapAdd, hostConfig.CapDrop)
	}

	// The compatibility API does not report the ulimits it was asked for reliably: the names are
	// those of the OCI runtime, the defaults of Podman are added and rootless Podman keeps
	// its own limits. A limit cannot change after the container was created, so the configured ones
	// are kept. podmanContainerCreateWarnings reports the ones which were not applied.
	if configuredUlimits := d.Get("ulimit").(*schema.Set); configuredUlimits.Len() > 0 {
		hostConfig.Ulimits = ulimitsToDockerUlimits(configuredUlimits)
	}

	if configuredDevices := d.Get("devices").(*schema.Set); configuredDevices.Len() > 0 {
		hostConfig.Devices = podmanContainerDevices(deviceSetToDockerDevices(configuredDevices), hostConfig.Devices)
	}

	configuredMounts := expandContainerMounts(d.Get("mounts").(*schema.Set))
	reportedTmpfs := hostConfig.Tmpfs
	hostConfig.Tmpfs = podmanContainerTmpfs(mapTypeMapValsToString(d.Get("tmpfs").(map[string]interface{})), reportedTmpfs, configuredMounts)
	if len(configuredMounts) > 0 && len(hostConfig.Mounts) == 0 {
		hostConfig.Mounts = podmanContainerMounts(configuredMounts, c.Mounts, reportedTmpfs)
	}

	var networks map[string]*network.EndpointSettings
	if c.NetworkSettings != nil {
		networks = c.NetworkSettings.Networks
	}
	hostConfig.NetworkMode = container.NetworkMode(podmanContainerNetworkMode(d.Get("network_mode").(string), string(hostConfig.NetworkMode), networks, lookups))

	return c
}

// podmanUsernsModePrivate is what Podman reports as the user namespace mode of a container
// which has a user namespace of its own.
const podmanUsernsModePrivate = "private"

// podmanContainerUsernsMode returns the user namespace mode for the state. Podman does not report
// the mode a container was created with: a container with a user namespace of its own is reported
// as 'private', whether it was created with 'keep-id', 'auto', 'nomap' or another mode of Podman,
// and a container in the user namespace of the host is reported without a mode. The configured mode
// is kept if it fits to what is reported.
func podmanContainerUsernsMode(configured string, reported string) string {
	if configured == "" {
		return reported
	}

	configuredIsHost := container.UsernsMode(configured).IsHost()
	switch {
	case reported == "":
		return configured
	case reported == podmanUsernsModePrivate && !configuredIsHost:
		return configured
	}

	return reported
}

// podmanContainerHealthcheck returns the healthcheck for the state. A duration or the number of
// retries which is zero asks the engine for its default. Docker reports zero for it, Podman the
// default it applied, e.g. a timeout of 30 seconds and 3 retries. The zero of the configuration is kept
// in this case, as the settings of a healthcheck cannot change after the container was created.
func podmanContainerHealthcheck(configured map[string]interface{}, reported container.HealthConfig) *container.HealthConfig {
	isZeroDuration := func(key string) bool {
		value, _ := configured[key].(string)
		duration, err := time.ParseDuration(value)
		return err != nil || duration == 0
	}

	if isZeroDuration("interval") {
		reported.Interval = 0
	}
	if isZeroDuration("timeout") {
		reported.Timeout = 0
	}
	if isZeroDuration("start_period") {
		reported.StartPeriod = 0
	}
	if isZeroDuration("start_interval") {
		reported.StartInterval = 0
	}
	if retries, _ := configured["retries"].(int); retries == 0 {
		reported.Retries = 0
	}

	return &reported
}

// podmanContainerCapabilities returns the added and dropped capabilities for the state.
// Podman does not report what was requested but how the effective capabilities differ from its
// default set, spelled without the 'CAP_' prefix: 'ALL' is expanded, dropping a capability which is
// not in the default set is not reported and neither is adding one which already is. The configured
// capabilities are kept as long as every reported capability is explained by them.
func podmanContainerCapabilities(configuredAdd, configuredDrop, reportedAdd, reportedDrop []string) ([]string, []string) {
	add, addAll := canonicalCapabilities(configuredAdd)
	drop, dropAll := canonicalCapabilities(configuredDrop)

	for _, capability := range reportedAdd {
		capability = canonicalCapability(capability)
		_, added := add[capability]
		_, dropped := drop[capability]
		if !added && (!addAll || dropped) {
			return reportedAdd, reportedDrop
		}
	}
	for _, capability := range reportedDrop {
		capability = canonicalCapability(capability)
		_, added := add[capability]
		_, dropped := drop[capability]
		if !dropped && (!dropAll || added) {
			return reportedAdd, reportedDrop
		}
	}

	return configuredAdd, configuredDrop
}

// canonicalSecurityOpt returns the spelling Podman reports a security option in.
func canonicalSecurityOpt(securityOpt string) string {
	securityOpt = strings.TrimSpace(securityOpt)
	switch securityOpt {
	case "no-new-privileges:true", "no-new-privileges=true":
		return "no-new-privileges"
	}

	return securityOpt
}

// podmanContainerSecurityOpts returns the security options for the state: the configured ones if
// Podman reports the same options, apart from their spelling ('no-new-privileges:true') and the
// 'unmask=all' it adds to privileged containers, the reported ones otherwise.
func podmanContainerSecurityOpts(configured, reported []string, privileged bool) []string {
	configuredSet := make(map[string]struct{}, len(configured))
	for _, securityOpt := range configured {
		configuredSet[canonicalSecurityOpt(securityOpt)] = struct{}{}
	}

	reportedSet := make(map[string]struct{}, len(reported))
	for _, securityOpt := range reported {
		securityOpt = canonicalSecurityOpt(securityOpt)
		if _, ok := configuredSet[securityOpt]; !ok && privileged && securityOpt == "unmask=all" {
			continue
		}
		reportedSet[securityOpt] = struct{}{}
	}

	if len(configuredSet) != len(reportedSet) {
		return reported
	}
	for securityOpt := range configuredSet {
		if _, ok := reportedSet[securityOpt]; !ok {
			return reported
		}
	}

	return configured
}

// canonicalUlimitName returns the name of a ulimit as Docker spells it: Podman
// reports 'RLIMIT_NOFILE' for 'nofile'.
func canonicalUlimitName(name string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(name)), "rlimit_")
}

// podmanUnappliedUlimits returns the names of the configured ulimits the container does not have.
func podmanUnappliedUlimits(configured, reported []*units.Ulimit) []string {
	reportedByName := make(map[string]*units.Ulimit, len(reported))
	for _, ulimit := range reported {
		if ulimit != nil {
			reportedByName[canonicalUlimitName(ulimit.Name)] = ulimit
		}
	}

	unapplied := make([]string, 0)
	for _, ulimit := range configured {
		if ulimit == nil {
			continue
		}
		reportedUlimit, ok := reportedByName[canonicalUlimitName(ulimit.Name)]
		if !ok || reportedUlimit.Soft != ulimit.Soft || reportedUlimit.Hard != ulimit.Hard {
			unapplied = append(unapplied, ulimit.Name)
		}
	}
	sort.Strings(unapplied)

	return unapplied
}

// podmanContainerDevices returns the devices for the state. Rootful Podman reports the devices of a
// container without their cgroup permissions, which are taken from the configuration. Rootless Podman
// mounts the devices into the container instead and does not report them at all, so the configured
// devices are kept as they cannot be compared with anything.
//
// Podman derives the path of a device on the host from its device numbers and does not tell a
// character device from a block device. '/dev/null' is reported as '/dev/ram3' on a host with RAM
// disks, like the Podman machine on WSL, as both have the numbers 1:3. The path in the container is
// reliable, so a device with an unknown path on the host is the configured one at the same path in
// the container, unless that one is reported as well.
func podmanContainerDevices(configured, reported []container.DeviceMapping) []container.DeviceMapping {
	if len(reported) == 0 {
		return configured
	}

	deviceContainerPath := func(device container.DeviceMapping) string {
		if device.PathInContainer == "" {
			return device.PathOnHost
		}
		return device.PathInContainer
	}

	permissionsByHostPath := make(map[string]string, len(configured))
	hostPathByContainerPath := make(map[string]string, len(configured))
	for _, device := range configured {
		permissionsByHostPath[device.PathOnHost] = device.CgroupPermissions
		hostPathByContainerPath[deviceContainerPath(device)] = device.PathOnHost
	}
	reportedHostPaths := make(map[string]struct{}, len(reported))
	for _, device := range reported {
		reportedHostPaths[device.PathOnHost] = struct{}{}
	}

	devices := make([]container.DeviceMapping, 0, len(reported))
	for _, device := range reported {
		if _, isConfigured := permissionsByHostPath[device.PathOnHost]; !isConfigured {
			if hostPath, ok := hostPathByContainerPath[deviceContainerPath(device)]; ok {
				if _, isReported := reportedHostPaths[hostPath]; !isReported {
					device.PathOnHost = hostPath
				}
			}
		}
		if device.CgroupPermissions == "" {
			device.CgroupPermissions = permissionsByHostPath[device.PathOnHost]
		}
		devices = append(devices, device)
	}

	return devices
}

// uploadCopyUIDGID returns the option of an upload which makes the engine take the owner and the
// group of a file from the archive. Docker does so if it is set and gives the file to root otherwise.
// The Docker compatible API of Podman reads the option the other way round: it keeps the owner and
// the group of the archive without the option and gives the file to the user of the container with it.
func uploadCopyUIDGID(owner string, group string, podman bool) bool {
	if podman {
		return false
	}

	return owner != "" || group != ""
}

// mountOptions splits comma separated mount options.
func mountOptions(options string) []string {
	result := make([]string, 0)
	for _, option := range strings.Split(options, ",") {
		if option = strings.TrimSpace(option); option != "" {
			result = append(result, option)
		}
	}

	return result
}

// mountOptionsContain returns true if all the wanted mount options are part of the given ones.
func mountOptionsContain(options string, wanted string) bool {
	present := make(map[string]struct{})
	for _, option := range mountOptions(options) {
		present[option] = struct{}{}
	}
	for _, option := range mountOptions(wanted) {
		if _, ok := present[option]; !ok {
			return false
		}
	}

	return true
}

// podmanContainerTmpfs returns the tmpfs mounts for the 'tmpfs' attribute. Podman adds its default
// options to the configured ones ('rw,noexec,nosuid' is reported as 'rw,noexec,nosuid,rprivate,nodev,tmpcopyup'),
// so the configured options are kept if they are all reported. It also lists the tmpfs mounts of the
// 'mounts' attribute here, which are left out.
func podmanContainerTmpfs(configured, reported map[string]string, configuredMounts []mount.Mount) map[string]string {
	tmpfsMountTargets := make(map[string]struct{})
	for _, configuredMount := range configuredMounts {
		if configuredMount.Type == mount.TypeTmpfs {
			tmpfsMountTargets[path.Clean(configuredMount.Target)] = struct{}{}
		}
	}

	var tmpfs map[string]string
	for target, options := range reported {
		configuredOptions, isConfigured := configured[target]
		if !isConfigured {
			if _, ok := tmpfsMountTargets[path.Clean(target)]; ok {
				continue
			}
		} else if mountOptionsContain(options, configuredOptions) {
			options = configuredOptions
		}

		if tmpfs == nil {
			tmpfs = make(map[string]string, len(reported))
		}
		tmpfs[target] = options
	}

	return tmpfs
}

// podmanContainerMounts returns the mounts for the 'mounts' attribute. Podman does not report how
// a mount was requested ('HostConfig.Mounts'), only the resulting mount points, where the ones of the
// 'mounts', 'volumes' and 'tmpfs' attributes and of the image cannot be told apart. So every configured
// mount is compared with its mount point: it is kept if the mount point is as configured, replaced by
// what is mounted there if it differs and left out if nothing is mounted at its target.
func podmanContainerMounts(configured []mount.Mount, reported []container.MountPoint, reportedTmpfs map[string]string) []mount.Mount {
	mountPoints := make(map[string]container.MountPoint, len(reported))
	for _, mountPoint := range reported {
		mountPoints[path.Clean(mountPoint.Destination)] = mountPoint
	}
	tmpfsTargets := make(map[string]struct{}, len(reportedTmpfs))
	for target := range reportedTmpfs {
		tmpfsTargets[path.Clean(target)] = struct{}{}
	}

	mounts := make([]mount.Mount, 0, len(configured))
	for _, configuredMount := range configured {
		target := path.Clean(configuredMount.Target)
		mountPoint, isMounted := mountPoints[target]

		if configuredMount.Type == mount.TypeTmpfs {
			_, isTmpfs := tmpfsTargets[target]
			if isTmpfs || (isMounted && mountPoint.Type == mount.TypeTmpfs) {
				mounts = append(mounts, configuredMount)
				continue
			}
		}
		if !isMounted {
			continue
		}
		if podmanMountPointMatches(configuredMount, mountPoint) {
			mounts = append(mounts, configuredMount)
			continue
		}

		reportedMount := mount.Mount{
			Type:     mountPoint.Type,
			Source:   mountPoint.Source,
			Target:   mountPoint.Destination,
			ReadOnly: !mountPoint.RW,
		}
		if mountPoint.Type == mount.TypeVolume {
			reportedMount.Source = mountPoint.Name
		}
		if mountPoint.Type == mount.TypeBind && configuredMount.BindOptions != nil {
			reportedMount.BindOptions = &mount.BindOptions{Propagation: mountPoint.Propagation}
		}
		mounts = append(mounts, reportedMount)
	}

	return mounts
}

// podmanMountPointMatches returns true if the mount point is the result of the given mount.
func podmanMountPointMatches(configured mount.Mount, mountPoint container.MountPoint) bool {
	if configured.Type != mountPoint.Type || configured.ReadOnly == mountPoint.RW {
		return false
	}

	switch configured.Type {
	case mount.TypeVolume:
		// a volume mount without a source is an anonymous volume with a generated name
		if configured.Source != "" && configured.Source != mountPoint.Name {
			return false
		}
	case mount.TypeBind:
		if path.Clean(configured.Source) != path.Clean(mountPoint.Source) && podmanMachinePath(configured.Source) != path.Clean(mountPoint.Source) {
			return false
		}
		if configured.BindOptions != nil && configured.BindOptions.Propagation != "" && configured.BindOptions.Propagation != mountPoint.Propagation {
			return false
		}
	}

	return true
}

// podmanMachinePath returns the path of a directory of a Windows host in the Podman machine,
// e.g. '/mnt/c/Users/me/data' for 'C:\Users\me\data' or 'C:/Users/me/data'. Podman translates the
// source of a bind mount like this and reports the translated path. It returns an empty path
// for everything which is not an absolute path of Windows.
func podmanMachinePath(hostPath string) string {
	if len(hostPath) < 3 || hostPath[1] != ':' || (hostPath[2] != '\\' && hostPath[2] != '/') {
		return ""
	}
	drive := hostPath[0] | 0x20 // lower case
	if drive < 'a' || drive > 'z' {
		return ""
	}

	return path.Clean("/mnt/" + string(drive) + strings.ReplaceAll(hostPath[2:], `\`, "/"))
}

const (
	// podmanSlirp4netnsNetworkMode and podmanPastaNetworkMode are the network modes of Podman which
	// connect a container to the network of the host without privileges. Both take options,
	// like 'slirp4netns:mtu=1400' or 'pasta:--mtu,1400', which Podman does not report.
	podmanSlirp4netnsNetworkMode = "slirp4netns"
	podmanPastaNetworkMode       = "pasta"
	// podmanPrivateNetworkMode is the network mode of Podman which gives a container the default
	// network of the engine. It is reported as what it stands for: 'bridge' for a rootful container
	// and 'slirp4netns' or 'pasta' for a rootless one.
	podmanPrivateNetworkMode = "private"
)

// podmanContainerNetworkMode returns the network mode for the state. Podman reports 'bridge' for
// every container which is attached to a network, also if the network mode is the name of a
// user-defined network or 'default', the ID of the container instead of its name for 'container:<name>',
// the modes 'slirp4netns' and 'pasta' without their options and what 'private' stands for instead of it.
// The configured mode is kept in these cases, as long as the container is attached to that network.
func podmanContainerNetworkMode(configured string, reported string, networks map[string]*network.EndpointSettings, lookups podmanContainerLookups) string {
	if configured == "" || configured == reported {
		return reported
	}

	configuredMode := container.NetworkMode(configured)
	switch {
	case configuredMode.IsContainer():
		reportedMode := container.NetworkMode(reported)
		if !reportedMode.IsContainer() || lookups.containerID == nil {
			return reported
		}
		if containerID := lookups.containerID(configuredMode.ConnectedContainer()); containerID != "" && containerID == reportedMode.ConnectedContainer() {
			return configured
		}
	case reported == podmanSlirp4netnsNetworkMode || reported == podmanPastaNetworkMode:
		if configured == podmanPrivateNetworkMode || strings.HasPrefix(configured, reported+":") {
			return configured
		}
		return reported
	case reported != "bridge":
		return reported
	case configuredMode.IsDefault() || configured == podmanPrivateNetworkMode:
		return configured
	case configuredMode.IsUserDefined():
		if podmanNetworksContain(networks, configured) {
			return configured
		}
		if lookups.networkName != nil {
			if networkName := lookups.networkName(configured); networkName != "" && podmanNetworksContain(networks, networkName) {
				return configured
			}
		}
	}

	return reported
}

// podmanNetworksContain returns true if the networks of a container contain the network with the given name or ID.
func podmanNetworksContain(networks map[string]*network.EndpointSettings, nameOrID string) bool {
	if _, ok := networks[nameOrID]; ok {
		return true
	}
	for _, endpoint := range networks {
		if endpoint != nil && endpoint.NetworkID == nameOrID {
			return true
		}
	}

	return false
}

// podmanContainerCreateWarnings returns the warnings for the settings of a container which Podman
// accepted but did not apply. They are kept in the state as configured, so they do not cause a diff.
// cgroupnsMode is the mode of the cgroup namespace of the container, which is not part of the given
// response of the Docker compatible API. It is not checked if it is empty.
func podmanContainerCreateWarnings(d *schema.ResourceData, c container.InspectResponse, cgroupnsMode string) diag.Diagnostics {
	if c.ContainerJSONBase == nil || c.HostConfig == nil || c.Config == nil { //nolint:staticcheck
		return nil
	}

	ignored := make([]string, 0)
	if domainname := d.Get("domainname").(string); domainname != "" && c.Config.Domainname != domainname {
		ignored = append(ignored, "domainname")
	}
	for _, name := range podmanUnappliedUlimits(ulimitsToDockerUlimits(d.Get("ulimit").(*schema.Set)), c.HostConfig.Ulimits) {
		ignored = append(ignored, "ulimit "+strconv.Quote(name))
	}
	if configuredCgroupnsMode := d.Get("cgroupns_mode").(string); configuredCgroupnsMode != "" && cgroupnsMode != "" && cgroupnsMode != configuredCgroupnsMode {
		ignored = append(ignored, fmt.Sprintf("cgroupns_mode (the container has the mode '%s')", cgroupnsMode))
	}
	if len(ignored) == 0 {
		return nil
	}

	return diag.Diagnostics{
		diag.Diagnostic{
			Severity: diag.Warning,
			Summary:  "Container settings are ignored by Podman",
			Detail:   fmt.Sprintf("Podman did not apply the following settings of the container '%s': %s", d.Get("name").(string), strings.Join(ignored, ", ")),
		},
	}
}

// podmanContainerAttributesWithoutUpdate returns those of the given attributes which the endpoint
// of Podman to update a container does not apply: it accepts the device limits and ignores them.
func podmanContainerAttributesWithoutUpdate(attributes []string) []string {
	ignored := make([]string, 0)
	for _, attribute := range attributes {
		switch attribute {
		case "device_read_bps", "device_read_iops", "device_write_bps", "device_write_iops":
			ignored = append(ignored, attribute)
		}
	}

	return ignored
}

// podmanMajorVersionAtLeast returns true if the given version of Podman is of the given major version
// or a newer one. An unknown version is assumed to be new enough.
func podmanMajorVersionAtLeast(podmanVersion string, major int) bool {
	actual, err := strconv.Atoi(strings.SplitN(podmanVersionNumberRegexp.FindString(podmanVersion), ".", 2)[0])
	if err != nil {
		return true
	}

	return actual >= major
}

// podmanSupportsContainerUpdate returns true if the given version of Podman implements the endpoint
// to update a container. An unknown version is assumed to support it.
func podmanSupportsContainerUpdate(podmanVersion string) bool {
	return podmanMajorVersionAtLeast(podmanVersion, podmanFirstVersionWithContainerUpdate)
}

// podmanContainerUnsupportedSetting returns the error for the first setting of a container which
// Podman would accept and silently ignore, so the container would not be what was asked for:
// GPU requests, device requests on a version of Podman which ignores them and another OCI runtime
// than the default one of the engine. The default runtime is only looked up if it is needed, an
// empty one skips the check of the runtime.
func podmanContainerUnsupportedSetting(gpus string, deviceRequests int, runtime string, podmanVersion string, defaultRuntime func() string) error {
	if gpus != "" {
		return fmt.Errorf("%s", podmanUnsupportedMessage(fmt.Sprintf("`gpus = %q` of docker_container", gpus), podmanNoGPURequestsReason))
	}
	if deviceRequests > 0 && !podmanMajorVersionAtLeast(podmanVersion, podmanFirstVersionWithDeviceRequests) {
		return fmt.Errorf("%s", podmanUnsupportedMessage("`device_requests` of docker_container",
			fmt.Sprintf(podmanNoDeviceRequestsReason, podmanVersion, podmanFirstVersionWithDeviceRequests)))
	}
	// 'oci' is what Podman reports as the runtime of every container
	if runtime != "" && runtime != podmanGenericRuntime {
		if engineRuntime := defaultRuntime(); engineRuntime != "" && engineRuntime != runtime {
			return fmt.Errorf("%s", podmanUnsupportedMessage(fmt.Sprintf("`runtime = %q` of docker_container", runtime),
				fmt.Sprintf(podmanNoRuntimeSelectionReason, engineRuntime)))
		}
	}

	return nil
}

// podmanContainerUnsupportedNetworkSetting returns the error for the first setting of the given
// 'networks_advanced' blocks which Podman accepts and ignores when a container is connected to a
// network: the link-local addresses, the driver options and the gateway priority of the endpoint.
func podmanContainerUnsupportedNetworkSetting(networksAdvanced []interface{}) error {
	for _, rawNetwork := range networksAdvanced {
		advancedNetwork, ok := rawNetwork.(map[string]interface{})
		if !ok {
			continue
		}

		setting := ""
		if linkLocalIPs, ok := advancedNetwork["link_local_ips"].(*schema.Set); ok && linkLocalIPs.Len() > 0 {
			setting = "link_local_ips"
		} else if driverOpts, ok := advancedNetwork["driver_opts"].(*schema.Set); ok && driverOpts.Len() > 0 {
			setting = "driver_opts"
		} else if gwPriority, ok := advancedNetwork["gw_priority"].(int); ok && gwPriority != 0 {
			setting = "gw_priority"
		}
		if setting != "" {
			return fmt.Errorf("%s", podmanUnsupportedMessage(fmt.Sprintf("`%s` of `networks_advanced` of docker_container", setting), podmanNoEndpointSettingReason))
		}
	}

	return nil
}

// podmanContainerUnsupportedHealthcheckSetting returns the error for the start interval of the
// given 'healthcheck' blocks. Podman accepts and ignores it since its Docker compatible API
// announces the API version 1.44 of Docker, older versions of Podman reject it when the
// container is created.
func podmanContainerUnsupportedHealthcheckSetting(healthcheck []interface{}) error {
	for _, rawHealthcheck := range healthcheck {
		configured, ok := rawHealthcheck.(map[string]interface{})
		if !ok {
			continue
		}
		startInterval, _ := configured["start_interval"].(string)
		if duration, err := time.ParseDuration(startInterval); err == nil && duration != 0 {
			return fmt.Errorf("%s", podmanUnsupportedMessage(fmt.Sprintf("`start_interval = %q` of the `healthcheck` of docker_container", startInterval), podmanNoHealthcheckStartIntervalReason))
		}
	}

	return nil
}

// podmanUnsupportedVolumeOption returns the error for a volume option of the mount with the given target.
func podmanUnsupportedVolumeOption(setting string, target string) error {
	return fmt.Errorf("%s", podmanUnsupportedMessage(fmt.Sprintf("`%s` of the `volume_options` of the mount '%s' of docker_container", setting, target), podmanNoVolumeOptionsReason))
}

// podmanContainerUnsupportedMountSetting returns the error for the first of the given mounts with
// volume options, which Podman accepts and ignores: the volume is created without the labels, the
// driver and its options, the content of the image is copied into it in spite of 'no_copy' and it
// is mounted as a whole in spite of 'subpath'. The driver 'local' is the one Podman uses anyway.
func podmanContainerUnsupportedMountSetting(mounts []mount.Mount) error {
	for _, configuredMount := range mounts {
		volumeOptions := configuredMount.VolumeOptions
		if configuredMount.Type != mount.TypeVolume || volumeOptions == nil {
			continue
		}

		switch {
		case volumeOptions.NoCopy:
			return podmanUnsupportedVolumeOption("no_copy", configuredMount.Target)
		case len(volumeOptions.Labels) > 0:
			return podmanUnsupportedVolumeOption("labels", configuredMount.Target)
		case volumeOptions.DriverConfig != nil && volumeOptions.DriverConfig.Name != "" && volumeOptions.DriverConfig.Name != podmanVolumeDriver:
			return podmanUnsupportedVolumeOption("driver_name", configuredMount.Target)
		case volumeOptions.DriverConfig != nil && len(volumeOptions.DriverConfig.Options) > 0:
			return podmanUnsupportedVolumeOption("driver_options", configuredMount.Target)
		case volumeOptions.Subpath != "":
			return podmanUnsupportedVolumeOption("subpath", configuredMount.Target)
		}
	}

	return nil
}

// podmanContainerUnsupportedPlannedMountSetting is podmanContainerUnsupportedMountSetting for the
// mounts of a plan. The plan does not give access to the options of a new or changed mount as a
// whole, only to their attributes one by one: changedKeys are the keys of the changed attributes of
// the 'mounts', like 'mounts.2635620190.volume_options.0.no_copy', and get returns their planned values.
func podmanContainerUnsupportedPlannedMountSetting(changedKeys []string, get func(key string) interface{}) error {
	keys := append([]string{}, changedKeys...)
	sort.Strings(keys)

	for _, key := range keys {
		parts := strings.Split(key, ".")
		if len(parts) < 5 || parts[0] != "mounts" || parts[2] != "volume_options" {
			continue
		}

		setting := parts[4]
		isSet := false
		switch value := get(key).(type) {
		case bool:
			isSet = setting == "no_copy" && value
		case string:
			switch setting {
			case "driver_name":
				isSet = value != "" && value != podmanVolumeDriver
			case "subpath", "driver_options":
				isSet = value != ""
			}
		case int:
			// the number of labels or driver options
			isSet = (setting == "labels" || setting == "driver_options") && len(parts) == 6 && value > 0
		}
		if isSet {
			target, _ := get(strings.Join(parts[:2], ".") + ".target").(string)
			return podmanUnsupportedVolumeOption(setting, target)
		}
	}

	return nil
}

// resourceDockerContainerCustomizeDiff replaces a container if one of its limits is removed, which
// an update cannot do, and adapts the plan of a container to Podman: it fails the plan for the
// settings Podman would silently ignore, like some settings of its networks, the volume options
// of its mounts and the start interval of its healthcheck, and replaces a container instead of updating it in place
// if the engine is a version of Podman without the endpoint to update a container, or for the
// settings this endpoint does not apply.
func resourceDockerContainerCustomizeDiff(ctx context.Context, d *schema.ResourceDiff, meta interface{}) error {
	if err := forceNewForRemovedContainerLimits(d); err != nil {
		return err
	}

	gpus, _ := d.Get("gpus").(string)
	runtime, _ := d.Get("runtime").(string)
	deviceRequests := 0
	if configuredDeviceRequests, ok := d.Get("device_requests").(*schema.Set); ok {
		deviceRequests = configuredDeviceRequests.Len()
	}

	var ignoredSetting error
	if networksAdvanced, ok := d.Get("networks_advanced").(*schema.Set); ok {
		ignoredSetting = podmanContainerUnsupportedNetworkSetting(networksAdvanced.List())
	}
	if mounts, ok := d.Get("mounts").(*schema.Set); ok && ignoredSetting == nil {
		ignoredSetting = podmanContainerUnsupportedMountSetting(expandContainerMounts(mounts))
	}
	if ignoredSetting == nil {
		ignoredSetting = podmanContainerUnsupportedPlannedMountSetting(d.GetChangedKeysPrefix("mounts"), d.Get)
	}
	if healthcheck, ok := d.Get("healthcheck").([]interface{}); ok && ignoredSetting == nil {
		ignoredSetting = podmanContainerUnsupportedHealthcheckSetting(healthcheck)
	}

	// only an existing container can be updated
	changed := make([]string, 0)
	if d.Id() != "" {
		for _, attribute := range containerUpdatableAttributes {
			if d.HasChange(attribute) {
				changed = append(changed, attribute)
			}
		}
	}
	if len(changed) == 0 && gpus == "" && deviceRequests == 0 && (runtime == "" || runtime == podmanGenericRuntime) && ignoredSetting == nil {
		return nil
	}

	providerConfig, ok := meta.(*ProviderConfig)
	if !ok || providerConfig == nil || !providerConfig.IsPodman(ctx) {
		return nil
	}
	if ignoredSetting != nil {
		return ignoredSetting
	}
	podmanVersion := providerConfig.PodmanVersion(ctx)

	defaultRuntime := func() string {
		dockerClient, err := providerConfig.MakeClient(ctx, nil)
		if err != nil {
			log.Printf("[DEBUG] failed to create the client to look up the default runtime of Podman: %s", err)
			return ""
		}
		info, err := dockerClient.Info(ctx)
		if err != nil {
			log.Printf("[DEBUG] failed to look up the default runtime of Podman: %s", err)
			return ""
		}
		return info.DefaultRuntime
	}
	if err := podmanContainerUnsupportedSetting(gpus, deviceRequests, runtime, podmanVersion, defaultRuntime); err != nil {
		return err
	}

	if podmanSupportsContainerUpdate(podmanVersion) {
		changed = podmanContainerAttributesWithoutUpdate(changed)
	}
	if len(changed) == 0 {
		return nil
	}

	log.Printf("[DEBUG] Podman %s cannot update a container in place, forcing the replacement for: %s", podmanVersion, strings.Join(changed, ", "))
	for _, attribute := range changed {
		// The count of a set of blocks only changes if a block is added or removed, so the changed
		// attributes of the blocks have to force the replacement as well
		if err := d.ForceNew(attribute); err != nil {
			return fmt.Errorf("failed to force the replacement of the container for %s: %w", attribute, err)
		}
		for _, key := range d.GetChangedKeysPrefix(attribute) {
			if key == attribute || !d.HasChange(key) {
				continue
			}
			if err := d.ForceNew(key); err != nil {
				return fmt.Errorf("failed to force the replacement of the container for %s: %w", key, err)
			}
		}
	}

	return nil
}
