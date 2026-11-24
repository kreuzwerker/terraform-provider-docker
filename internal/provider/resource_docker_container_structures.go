package provider

import (
	"errors"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types/blkiodev"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/go-connections/nat"
	"github.com/docker/go-units"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

type byPortAndProtocol []string

func (s byPortAndProtocol) Len() int {
	return len(s)
}

func (s byPortAndProtocol) Swap(i, j int) {
	s[i], s[j] = s[j], s[i]
}

func (s byPortAndProtocol) Less(i, j int) bool {
	iSplit := strings.Split(string(s[i]), "/")
	iPort, _ := strconv.Atoi(iSplit[0])
	jSplit := strings.Split(string(s[j]), "/")
	jPort, _ := strconv.Atoi(jSplit[0])
	return iPort < jPort
}

func flattenContainerPorts(in nat.PortMap) []interface{} {
	out := make([]interface{}, 0)

	var internalPortKeys []string
	for portAndProtocolKeys := range in {
		internalPortKeys = append(internalPortKeys, string(portAndProtocolKeys))
	}
	sort.Sort(byPortAndProtocol(internalPortKeys))

	for _, portKey := range internalPortKeys {
		portBindings := in[nat.Port(portKey)]
		for _, portBinding := range portBindings {
			m := make(map[string]interface{})
			portProtocolSplit := strings.Split(string(portKey), "/")
			convertedInternal, _ := strconv.Atoi(portProtocolSplit[0])
			convertedExternal, _ := strconv.Atoi(portBinding.HostPort)
			m["internal"] = convertedInternal
			m["external"] = convertedExternal
			m["ip"] = portBinding.HostIP
			m["protocol"] = portProtocolSplit[1]
			out = append(out, m)
		}
	}
	return out
}

func flattenContainerNetworks(in *container.NetworkSettings) []interface{} {
	out := make([]interface{}, 0)
	if in == nil || in.Networks == nil || len(in.Networks) == 0 {
		return out
	}

	networks := in.Networks
	for networkName, networkData := range networks {
		m := make(map[string]interface{})
		m["network_name"] = networkName
		m["ip_address"] = networkData.IPAddress
		m["ip_prefix_length"] = networkData.IPPrefixLen
		m["gateway"] = networkData.Gateway
		m["global_ipv6_address"] = networkData.GlobalIPv6Address
		m["global_ipv6_prefix_length"] = networkData.GlobalIPv6PrefixLen
		m["ipv6_gateway"] = networkData.IPv6Gateway
		m["mac_address"] = networkData.MacAddress
		out = append(out, m)
	}
	return out
}

func flattenContainerNetworksAdvanced(in map[string]*network.EndpointSettings) *schema.Set {
	out := make([]interface{}, 0)
	if len(in) == 0 {
		return schema.NewSet(schema.HashString, make([]interface{}, 0))
	}

	for networkName, endpoint := range in {
		m := make(map[string]interface{})
		if endpoint != nil && endpoint.NetworkID != "" {
			m["name"] = endpoint.NetworkID
		} else {
			m["name"] = networkName
		}

		if endpoint != nil {
			if len(endpoint.Aliases) > 0 {
				m["aliases"] = stringSliceToSchemaSet(endpoint.Aliases)
			}
			if endpoint.IPAMConfig != nil {
				if endpoint.IPAMConfig.IPv4Address != "" {
					m["ipv4_address"] = endpoint.IPAMConfig.IPv4Address
				}
				if endpoint.IPAMConfig.IPv6Address != "" {
					m["ipv6_address"] = endpoint.IPAMConfig.IPv6Address
				}
				if len(endpoint.IPAMConfig.LinkLocalIPs) > 0 {
					m["link_local_ips"] = stringSliceToSchemaSet(endpoint.IPAMConfig.LinkLocalIPs)
				}
			}
			if endpoint.MacAddress != "" {
				m["mac_address"] = endpoint.MacAddress
			}
			if len(endpoint.DriverOpts) > 0 {
				m["driver_opts"] = stringSliceToSchemaSet(mapTypeMapValsToStringSlice(mapStringStringToMapStringInterface(endpoint.DriverOpts)))
			}
			if endpoint.GwPriority != 0 {
				m["gw_priority"] = endpoint.GwPriority
			}
		}

		out = append(out, m)
	}

	networksAdvancedResource := resourceDockerContainer().Schema["networks_advanced"].Elem.(*schema.Resource)
	f := schema.HashResource(networksAdvancedResource)
	return schema.NewSet(f, out)
}

func throttleDeviceSetToDockerThrottleDevices(in *schema.Set) []*blkiodev.ThrottleDevice {
	if in == nil || in.Len() == 0 {
		return nil
	}

	out := make([]*blkiodev.ThrottleDevice, 0, in.Len())
	for _, raw := range in.List() {
		m := raw.(map[string]interface{})
		path := m["path"].(string)
		rate := m["rate"].(int)
		out = append(out, &blkiodev.ThrottleDevice{
			Path: path,
			Rate: uint64(rate),
		})
	}
	return out
}

func flattenThrottleDevices(fieldName string, in []*blkiodev.ThrottleDevice) *schema.Set {
	containerResource := resourceDockerContainer()
	throttleResource := containerResource.Schema[fieldName].Elem.(*schema.Resource)
	f := schema.HashResource(throttleResource)

	if len(in) == 0 {
		return schema.NewSet(f, make([]interface{}, 0))
	}

	out := make([]interface{}, 0, len(in))
	for _, v := range in {
		if v == nil {
			continue
		}
		out = append(out, map[string]interface{}{
			"path": v.Path,
			"rate": int(v.Rate),
		})
	}
	return schema.NewSet(f, out)
}

func flattenDeviceCgroupRules(in []string) []interface{} {
	out := make([]interface{}, len(in))
	for i, rule := range in {
		out[i] = rule
	}
	return out
}

func stringListToStringSlice(stringList []interface{}) []string {
	ret := []string{}
	for _, v := range stringList {
		if v == nil {
			ret = append(ret, "")
			continue
		}
		ret = append(ret, v.(string))
	}
	return ret
}

func stringSetToStringSlice(stringSet *schema.Set) []string {
	ret := []string{}
	if stringSet == nil {
		return ret
	}
	for _, envVal := range stringSet.List() {
		ret = append(ret, envVal.(string))
	}
	return ret
}

func stringSetToMapStringString(stringSet *schema.Set) map[string]string {
	ret := map[string]string{}
	if stringSet == nil {
		return ret
	}
	for _, envVal := range stringSet.List() {
		envValSplit := strings.SplitN(envVal.(string), "=", 2)
		if len(envValSplit) != 2 {
			continue
		}
		ret[envValSplit[0]] = envValSplit[1]
	}
	return ret
}

func mapTypeMapValsToString(typeMap map[string]interface{}) map[string]string {
	mapped := make(map[string]string, len(typeMap))
	for k, v := range typeMap {
		mapped[k] = v.(string)
	}
	return mapped
}

// mapTypeMapValsToStringSlice maps a map to a slice with '=': e.g. foo = "bar" -> 'foo=bar'
func mapTypeMapValsToStringSlice(typeMap map[string]interface{}) []string {
	mapped := make([]string, 0)
	for k, v := range typeMap {
		if len(k) > 0 {
			mapped = append(mapped, k+"="+v.(string))
		}
	}
	return mapped
}

func portSetToDockerPorts(ports []interface{}) (map[nat.Port]struct{}, map[nat.Port][]nat.PortBinding) {
	retExposedPorts := map[nat.Port]struct{}{}
	retPortBindings := map[nat.Port][]nat.PortBinding{}

	for _, portInt := range ports {
		port := portInt.(map[string]interface{})
		internal := port["internal"].(int)
		protocol := port["protocol"].(string)

		exposedPort := nat.Port(strconv.Itoa(internal) + "/" + protocol)
		retExposedPorts[exposedPort] = struct{}{}

		portBinding := nat.PortBinding{}

		external, extOk := port["external"].(int)
		if extOk {
			portBinding.HostPort = strconv.Itoa(external)
		}

		ip, ipOk := port["ip"].(string)
		if ipOk {
			portBinding.HostIP = ip
		}

		if extOk || ipOk {
			retPortBindings[exposedPort] = append(retPortBindings[exposedPort], portBinding)
		}
	}

	return retExposedPorts, retPortBindings
}

func ulimitsToDockerUlimits(extraUlimits *schema.Set) []*units.Ulimit {
	retExtraUlimits := []*units.Ulimit{}

	for _, ulimitInt := range extraUlimits.List() {
		ulimits := ulimitInt.(map[string]interface{})
		u := &units.Ulimit{
			Name: ulimits["name"].(string),
			Soft: int64(ulimits["soft"].(int)),
			Hard: int64(ulimits["hard"].(int)),
		}
		retExtraUlimits = append(retExtraUlimits, u)
	}

	return retExtraUlimits
}

func extraHostsSetToContainerExtraHosts(extraHosts *schema.Set) []string {
	retExtraHosts := []string{}

	for _, hostInt := range extraHosts.List() {
		host := hostInt.(map[string]interface{})
		ip := host["ip"].(string)
		hostname := host["host"].(string)
		retExtraHosts = append(retExtraHosts, hostname+":"+ip)
	}

	return retExtraHosts
}

func volumeSetToDockerVolumes(volumes *schema.Set) (map[string]struct{}, []string, []string, error) {
	retVolumeMap := map[string]struct{}{}
	retHostConfigBinds := []string{}
	retVolumeFromContainers := []string{}

	for _, volumeInt := range volumes.List() {
		volume := volumeInt.(map[string]interface{})
		fromContainer := volume["from_container"].(string)
		containerPath := volume["container_path"].(string)
		volumeName := volume["volume_name"].(string)
		hostPath := volume["host_path"].(string)
		if len(hostPath) != 0 {
			volumeName = hostPath
		}
		readOnly := volume["read_only"].(bool)
		selinuxRelabel := volume["selinux_relabel"].(string)

		switch {
		case len(fromContainer) == 0 && len(containerPath) == 0:
			return retVolumeMap, retHostConfigBinds, retVolumeFromContainers, errors.New("volume entry without container path or source container")
		case len(fromContainer) != 0 && len(containerPath) != 0:
			return retVolumeMap, retHostConfigBinds, retVolumeFromContainers, errors.New("both a container and a path specified in a volume entry")
		case len(fromContainer) != 0:
			retVolumeFromContainers = append(retVolumeFromContainers, fromContainer)
		case len(volumeName) != 0:
			readWrite := "rw"
			if readOnly {
				readWrite = "ro"
			}
			if len(selinuxRelabel) != 0 {
				readWrite += "," + selinuxRelabel
			}
			retVolumeMap[containerPath] = struct{}{}
			retHostConfigBinds = append(retHostConfigBinds, volumeName+":"+containerPath+":"+readWrite)
		default:
			retVolumeMap[containerPath] = struct{}{}
		}
	}

	return retVolumeMap, retHostConfigBinds, retVolumeFromContainers, nil
}

// deviceRequestsSetToDockerRequests converts device_requests schema to Docker DeviceRequest structs
func deviceRequestsSetToDockerRequests(deviceRequests *schema.Set) []container.DeviceRequest {
	var dockerRequests []container.DeviceRequest

	for _, requestInt := range deviceRequests.List() {
		requestMap := requestInt.(map[string]interface{})

		deviceRequest := container.DeviceRequest{
			Driver: requestMap["driver"].(string),
			Count:  requestMap["count"].(int),
		}

		// Handle device_ids
		if deviceIDs, ok := requestMap["device_ids"]; ok && deviceIDs != nil {
			deviceRequest.DeviceIDs = stringSetToStringSlice(deviceIDs.(*schema.Set))
		}

		// Handle capabilities
		if capabilities, ok := requestMap["capabilities"]; ok && capabilities != nil {
			capabilityList := stringSetToStringSlice(capabilities.(*schema.Set))
			deviceRequest.Capabilities = [][]string{capabilityList}
		}

		// Handle options
		if options, ok := requestMap["options"]; ok && options != nil {
			deviceRequest.Options = mapTypeMapValsToString(options.(map[string]interface{}))
		}

		dockerRequests = append(dockerRequests, deviceRequest)
	}

	return dockerRequests
}

func deviceSetToDockerDevices(devices *schema.Set) []container.DeviceMapping {
	retDevices := []container.DeviceMapping{}
	for _, deviceInt := range devices.List() {
		deviceMap := deviceInt.(map[string]interface{})
		hostPath := deviceMap["host_path"].(string)
		containerPath := deviceMap["container_path"].(string)
		permissions := deviceMap["permissions"].(string)

		// Default container_path to host_path if not specified
		if len(containerPath) == 0 {
			containerPath = hostPath
		}

		device := container.DeviceMapping{
			PathOnHost:        hostPath,
			PathInContainer:   containerPath,
			CgroupPermissions: permissions,
		}
		retDevices = append(retDevices, device)
	}
	return retDevices
}

// expandContainerMounts converts the mounts schema to Docker mounts
func expandContainerMounts(mounts *schema.Set) []mount.Mount {
	retMounts := []mount.Mount{}
	if mounts == nil {
		return retMounts
	}

	for _, rawMount := range mounts.List() {
		rawMount := rawMount.(map[string]interface{})
		mountType := mount.Type(rawMount["type"].(string))
		mountInstance := mount.Mount{
			Type:   mountType,
			Target: rawMount["target"].(string),
			Source: rawMount["source"].(string),
		}
		if value, ok := rawMount["read_only"]; ok {
			mountInstance.ReadOnly = value.(bool)
		}

		switch mountType {
		case mount.TypeBind:
			if value, ok := rawMount["bind_options"]; ok {
				if len(value.([]interface{})) > 0 {
					mountInstance.BindOptions = &mount.BindOptions{}
					for _, rawBindOptions := range value.([]interface{}) {
						rawBindOptions := rawBindOptions.(map[string]interface{})
						if value, ok := rawBindOptions["propagation"]; ok {
							mountInstance.BindOptions.Propagation = mount.Propagation(value.(string))
						}
					}
				}
			}
		case mount.TypeVolume:
			if value, ok := rawMount["volume_options"]; ok {
				if len(value.([]interface{})) > 0 {
					mountInstance.VolumeOptions = &mount.VolumeOptions{}
					for _, rawVolumeOptions := range value.([]interface{}) {
						rawVolumeOptions := rawVolumeOptions.(map[string]interface{})
						if value, ok := rawVolumeOptions["no_copy"]; ok {
							mountInstance.VolumeOptions.NoCopy = value.(bool)
						}
						if value, ok := rawVolumeOptions["labels"]; ok {
							mountInstance.VolumeOptions.Labels = labelSetToMap(value.(*schema.Set))
						}
						// because it is not possible to nest maps
						if value, ok := rawVolumeOptions["driver_name"]; ok {
							if mountInstance.VolumeOptions.DriverConfig == nil {
								mountInstance.VolumeOptions.DriverConfig = &mount.Driver{}
							}
							mountInstance.VolumeOptions.DriverConfig.Name = value.(string)
						}
						if value, ok := rawVolumeOptions["driver_options"]; ok {
							if mountInstance.VolumeOptions.DriverConfig == nil {
								mountInstance.VolumeOptions.DriverConfig = &mount.Driver{}
							}
							mountInstance.VolumeOptions.DriverConfig.Options = mapTypeMapValsToString(value.(map[string]interface{}))
						}
						if value, ok := rawVolumeOptions["subpath"]; ok {
							mountInstance.VolumeOptions.Subpath = value.(string)
						}
					}
				}
			}
		case mount.TypeTmpfs:
			if value, ok := rawMount["tmpfs_options"]; ok {
				if len(value.([]interface{})) > 0 {
					mountInstance.TmpfsOptions = &mount.TmpfsOptions{}
					for _, rawTmpfsOptions := range value.([]interface{}) {
						rawTmpfsOptions := rawTmpfsOptions.(map[string]interface{})
						if value, ok := rawTmpfsOptions["size_bytes"]; ok {
							mountInstance.TmpfsOptions.SizeBytes = (int64)(value.(int))
						}
						if value, ok := rawTmpfsOptions["mode"]; ok {
							mountInstance.TmpfsOptions.Mode = os.FileMode(value.(int))
						}
					}
				}
			}
		}

		retMounts = append(retMounts, mountInstance)
	}

	return retMounts
}

func getDockerContainerMounts(container container.InspectResponse) []map[string]interface{} {
	mounts := []map[string]interface{}{}
	for _, mount := range container.HostConfig.Mounts {
		m := map[string]interface{}{
			"target":    mount.Target,
			"source":    mount.Source,
			"type":      mount.Type,
			"read_only": mount.ReadOnly,
		}
		if mount.BindOptions != nil {
			m["bind_options"] = []map[string]interface{}{
				{
					"propagation": mount.BindOptions.Propagation,
				},
			}
		}
		if mount.VolumeOptions != nil {
			labels := []map[string]string{}
			for k, v := range mount.VolumeOptions.Labels {
				labels = append(labels, map[string]string{
					"label":  k,
					"volume": v,
				})
			}
			opt := map[string]interface{}{
				"no_copy": mount.VolumeOptions.NoCopy,
				"labels":  labels,
			}
			if mount.VolumeOptions.DriverConfig != nil {
				opt["driver_name"] = mount.VolumeOptions.DriverConfig.Name
				opt["driver_options"] = mount.VolumeOptions.DriverConfig.Options
			}
			if mount.VolumeOptions.Subpath != "" {
				opt["subpath"] = mount.VolumeOptions.Subpath
			}
			m["volume_options"] = []map[string]interface{}{
				opt,
			}
		}
		if mount.TmpfsOptions != nil {
			m["tmpfs_options"] = []map[string]interface{}{
				{
					"size_bytes": mount.TmpfsOptions.SizeBytes,
					"mode":       mount.TmpfsOptions.Mode,
				},
			}
		}
		mounts = append(mounts, m)
	}

	return mounts
}

func flattenExtraHosts(in []string) []interface{} {
	extraHosts := make([]interface{}, len(in))
	for i, extraHost := range in {
		extraHostSplit := strings.Split(extraHost, ":")
		extraHosts[i] = map[string]interface{}{
			"host": extraHostSplit[0],
			"ip":   extraHostSplit[1],
		}
	}

	return extraHosts
}

func flattenUlimits(in []*units.Ulimit) []interface{} {
	ulimits := make([]interface{}, len(in))
	for i, ul := range in {
		ulimits[i] = map[string]interface{}{
			"name": ul.Name,
			"soft": ul.Soft,
			"hard": ul.Hard,
		}
	}

	return ulimits
}

func flattenDevices(in []container.DeviceMapping, configuredDevices *schema.Set) []interface{} {
	devices := make([]interface{}, len(in))
	configuredDevicesByHostPath := map[string]struct{}{}
	for _, configuredDeviceRaw := range configuredDevices.List() {
		configuredDevice := configuredDeviceRaw.(map[string]interface{})
		hostPath, ok := configuredDevice["host_path"].(string)
		if !ok || hostPath == "" {
			continue
		}
		if containerPath, ok := configuredDevice["container_path"].(string); !ok || containerPath == "" {
			continue
		}
		configuredDevicesByHostPath[hostPath] = struct{}{}
	}

	for i, device := range in {
		deviceMap := map[string]interface{}{
			"host_path":   device.PathOnHost,
			"permissions": device.CgroupPermissions,
		}

		// Only set container_path if it was explicitly configured by the user.
		if _, ok := configuredDevicesByHostPath[device.PathOnHost]; ok {
			deviceMap["container_path"] = device.PathInContainer
		}

		devices[i] = deviceMap
	}

	return devices
}

// flattenDeviceRequests converts Docker DeviceRequest structs back to device_requests schema
func flattenDeviceRequests(deviceRequests []container.DeviceRequest) []interface{} {
	requests := make([]interface{}, len(deviceRequests))
	for i, req := range deviceRequests {
		requestMap := map[string]interface{}{
			"driver": req.Driver,
			"count":  req.Count,
		}

		if len(req.DeviceIDs) > 0 {
			requestMap["device_ids"] = req.DeviceIDs
		}

		if len(req.Capabilities) > 0 && req.Capabilities[0] != nil && len(req.Capabilities[0]) > 0 {
			requestMap["capabilities"] = req.Capabilities[0]
		}

		if len(req.Options) > 0 {
			requestMap["options"] = req.Options
		}

		requests[i] = requestMap
	}

	return requests
}

// containerHasHealthcheck returns true if the container reports a health state. Docker reports none
// for a container without a healthcheck, older versions of Podman report an empty one.
func containerHasHealthcheck(c container.InspectResponse) bool {
	if c.ContainerJSONBase == nil || c.State == nil || c.State.Health == nil { //nolint:staticcheck
		return false
	}
	if c.State.Health.Status != "" {
		return true
	}

	return c.Config != nil && c.Config.Healthcheck != nil && len(c.Config.Healthcheck.Test) > 0
}
