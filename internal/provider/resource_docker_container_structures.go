package provider

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/containerd/platforms"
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

// containerPortKey identifies the container side of a published port.
func containerPortKey(port map[string]interface{}) string {
	return fmt.Sprintf("%v/%v", port["internal"], port["protocol"])
}

// containerPortsEquivalent returns true if both lists publish the same ports, in whatever order.
// The engine reports the ports sorted by the container port, which is not the order of the
// configuration. A port without a host port, which is left to the engine, matches any host port.
func containerPortsEquivalent(oldPorts []interface{}, newPorts []interface{}) bool {
	if len(oldPorts) != len(newPorts) {
		return false
	}

	remaining := make([]map[string]interface{}, 0, len(oldPorts))
	for _, rawPort := range oldPorts {
		port, ok := rawPort.(map[string]interface{})
		if !ok {
			return false
		}
		remaining = append(remaining, port)
	}
	take := func(matches func(oldPort map[string]interface{}) bool) bool {
		for i, oldPort := range remaining {
			if matches(oldPort) {
				remaining = append(remaining[:i], remaining[i+1:]...)
				return true
			}
		}
		return false
	}

	// the ports with a host port first, so a port without one does not take their counterpart
	withoutHostPort := make([]map[string]interface{}, 0)
	for _, rawPort := range newPorts {
		newPort, ok := rawPort.(map[string]interface{})
		if !ok {
			return false
		}
		if external, _ := newPort["external"].(int); external == 0 {
			withoutHostPort = append(withoutHostPort, newPort)
			continue
		}
		if !take(func(oldPort map[string]interface{}) bool {
			return containerPortKey(oldPort) == containerPortKey(newPort) && oldPort["external"] == newPort["external"] && oldPort["ip"] == newPort["ip"]
		}) {
			return false
		}
	}
	for _, newPort := range withoutHostPort {
		if !take(func(oldPort map[string]interface{}) bool {
			return containerPortKey(oldPort) == containerPortKey(newPort) && oldPort["ip"] == newPort["ip"]
		}) {
			return false
		}
	}

	return true
}

func flattenContainerNetworks(in *container.NetworkSettings) []interface{} {
	out := make([]interface{}, 0)
	if in == nil || in.Networks == nil || len(in.Networks) == 0 {
		return out
	}

	// sorted by the name of the network, so the order does not change from one read to the next
	networks := in.Networks
	networkNames := make([]string, 0, len(networks))
	for networkName := range networks {
		networkNames = append(networkNames, networkName)
	}
	sort.Strings(networkNames)

	for _, networkName := range networkNames {
		networkData := networks[networkName]
		if networkData == nil {
			continue
		}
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

// connectedNetworksAdvanced returns the configured networks of a container it is still connected
// to, and true if it was disconnected from at least one of them. A network is configured by its
// name or its ID, while the engines report the endpoints of a container by the name of the network
// and Podman reports the name as the ID as well. So a configured network which is not found among
// the endpoints is resolved with resolveNetwork, which returns the name and the ID of the network
// or false if they are not known. A network which cannot be resolved counts as connected: the
// container is only reported as disconnected if this is certain.
func connectedNetworksAdvanced(configured []interface{}, endpoints map[string]*network.EndpointSettings, resolveNetwork func(nameOrID string) (string, string, bool)) ([]interface{}, bool) {
	isConnected := func(nameOrID string) bool {
		if _, ok := endpoints[nameOrID]; ok {
			return true
		}
		for _, endpoint := range endpoints {
			if endpoint != nil && endpoint.NetworkID == nameOrID {
				return true
			}
		}
		return false
	}

	connected := make([]interface{}, 0, len(configured))
	for _, rawNetwork := range configured {
		configuredNetwork, ok := rawNetwork.(map[string]interface{})
		if !ok {
			connected = append(connected, rawNetwork)
			continue
		}
		nameOrID, _ := configuredNetwork["name"].(string)
		if nameOrID == "" || isConnected(nameOrID) {
			connected = append(connected, rawNetwork)
			continue
		}
		if resolveNetwork == nil {
			connected = append(connected, rawNetwork)
			continue
		}
		name, id, ok := resolveNetwork(nameOrID)
		if !ok || isConnected(name) || isConnected(id) {
			connected = append(connected, rawNetwork)
		}
	}

	return connected, len(connected) != len(configured)
}

// containerNetworkDataNames returns the names of the networks of the 'network_data' attribute.
func containerNetworkDataNames(networkData interface{}) []string {
	rawNetworks, _ := networkData.([]interface{})
	names := make([]string, 0, len(rawNetworks))
	for _, rawNetwork := range rawNetworks {
		if networkSettings, ok := rawNetwork.(map[string]interface{}); ok {
			if name, _ := networkSettings["network_name"].(string); name != "" {
				names = append(names, name)
			}
		}
	}

	return names
}

// newlyConnectedNetworks returns the names of the networks a container was connected to outside of
// Terraform, sorted: the networks of its endpoints which are not configured with 'networks_advanced'
// and which the container was not attached to when it was read the last time (knownNetworks, the
// names of 'network_data'). That leaves out the network of the 'network_mode' and whatever else the
// engine attaches a container to on its own. Without known networks, as after an import, nothing
// can be told apart. resolveNetwork returns the name and the ID of a network given by either of them.
func newlyConnectedNetworks(configured []interface{}, knownNetworks []string, endpoints map[string]*network.EndpointSettings, resolveNetwork func(nameOrID string) (string, string, bool)) []string {
	if len(knownNetworks) == 0 {
		return nil
	}

	expected := make(map[string]struct{}, len(knownNetworks)+3*len(configured))
	for _, name := range knownNetworks {
		expected[name] = struct{}{}
	}
	for _, rawNetwork := range configured {
		configuredNetwork, ok := rawNetwork.(map[string]interface{})
		if !ok {
			continue
		}
		nameOrID, _ := configuredNetwork["name"].(string)
		if nameOrID == "" {
			continue
		}
		expected[nameOrID] = struct{}{}
		if _, isEndpoint := endpoints[nameOrID]; isEndpoint || resolveNetwork == nil {
			continue
		}
		if name, id, ok := resolveNetwork(nameOrID); ok {
			expected[name] = struct{}{}
			expected[id] = struct{}{}
		}
	}

	connected := make([]string, 0)
	for name, endpoint := range endpoints {
		if _, ok := expected[name]; ok {
			continue
		}
		if endpoint != nil && endpoint.NetworkID != "" {
			if _, ok := expected[endpoint.NetworkID]; ok {
				continue
			}
		}
		connected = append(connected, name)
	}
	sort.Strings(connected)

	return connected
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
						// an empty block is nil
						rawBindOptions, ok := rawBindOptions.(map[string]interface{})
						if !ok {
							continue
						}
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
						// an empty block is nil
						rawVolumeOptions, ok := rawVolumeOptions.(map[string]interface{})
						if !ok {
							continue
						}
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
						// an empty block is nil
						rawTmpfsOptions, ok := rawTmpfsOptions.(map[string]interface{})
						if !ok {
							continue
						}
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
		// only the first colon separates the host from its address, an IPv6 address has more of them
		host, ip, _ := strings.Cut(extraHost, ":")
		extraHosts[i] = map[string]interface{}{
			"host": host,
			"ip":   ip,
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

// containerImageForState returns the value of the 'image' attribute for a container.
//
// Docker reports the image exactly as it was passed when the container was created. Podman always
// reports the fully qualified name of the image, no matter whether the container was created from
// a short name ('busybox:1.35.0' is reported as 'docker.io/library/busybox:1.35.0'), a digest or an
// image ID. The configured value is kept if it is another spelling of the reported name or, if
// resolveImageID is given, resolves to the image of the container. resolveImageID is only passed for
// Podman and returns the ID of the image with the given name, or an empty string.
func containerImageForState(configured string, c container.InspectResponse, resolveImageID func(image string) string) string {
	// If the configured value begins with sha256: then we need to use {{ .Image }} value.
	// If not, we can use Config.Image
	// See https://github.com/kreuzwerker/terraform-provider-docker/issues/426#issuecomment-2828954974 for more details
	if strings.HasPrefix(configured, "sha256:") {
		return c.Image //nolint:staticcheck
	}
	if configured != "" && imageNamesEqual(configured, c.Config.Image) {
		return configured
	}
	if resolveImageID != nil {
		// Nothing is configured when a container is imported. The name Podman reports is not what
		// the container was created from, so the image ID is used, as the attribute is documented.
		if configured == "" {
			return c.Image //nolint:staticcheck
		}
		if imageID := resolveImageID(configured); imageID != "" && imageID == c.Image { //nolint:staticcheck
			return configured
		}
	}

	return c.Config.Image
}

// linuxSignals are the numbers of the signals on Linux, the platform of the containers.
// They do not depend on the platform Terraform runs on.
var linuxSignals = map[string]int{
	"HUP": 1, "INT": 2, "QUIT": 3, "ILL": 4, "TRAP": 5, "ABRT": 6, "IOT": 6, "BUS": 7, "FPE": 8,
	"KILL": 9, "USR1": 10, "SEGV": 11, "USR2": 12, "PIPE": 13, "ALRM": 14, "TERM": 15, "STKFLT": 16,
	"CHLD": 17, "CLD": 17, "CONT": 18, "STOP": 19, "TSTP": 20, "TTIN": 21, "TTOU": 22, "URG": 23,
	"XCPU": 24, "XFSZ": 25, "VTALRM": 26, "PROF": 27, "WINCH": 28, "IO": 29, "POLL": 29, "PWR": 30,
	"SYS": 31, "RTMIN": 34, "RTMAX": 64,
}

// parseLinuxSignal returns the number of a signal which is given by its number ('15') or
// its name with or without the 'SIG' prefix ('SIGTERM', 'term', 'RTMIN+3').
func parseLinuxSignal(rawSignal string) (int, bool) {
	rawSignal = strings.TrimSpace(rawSignal)
	if number, err := strconv.Atoi(rawSignal); err == nil {
		return number, number > 0
	}

	name := strings.TrimPrefix(strings.ToUpper(rawSignal), "SIG")
	offset := 0
	if index := strings.IndexAny(name, "+-"); index > 0 {
		parsedOffset, err := strconv.Atoi(name[index:])
		if err != nil {
			return 0, false
		}
		offset = parsedOffset
		name = name[:index]
		if name != "RTMIN" && name != "RTMAX" {
			return 0, false
		}
	}

	number, ok := linuxSignals[name]
	if !ok {
		return 0, false
	}

	return number + offset, true
}

// containerPlatformForState returns the value of the 'platform' attribute for a container. The
// engines only report the operating system of a container, e.g. 'linux' for 'linux/amd64'. The
// configured platform is kept if it is a platform of the reported operating system.
func containerPlatformForState(configured string, reported string) string {
	if configured == "" || configured == reported {
		return reported
	}

	platform, err := platforms.Parse(configured)
	if err != nil || platform.OS != reported {
		return reported
	}

	return configured
}

// stopSignalForState returns the value of the 'stop_signal' attribute for a container. Docker reports
// the signal as it was configured, Podman reports its number ('15' for 'SIGTERM'). The configured
// value is kept if it is another spelling of the reported signal.
func stopSignalForState(configured string, reported string) string {
	if configured == "" || configured == reported {
		return reported
	}

	configuredSignal, configuredOk := parseLinuxSignal(configured)
	reportedSignal, reportedOk := parseLinuxSignal(reported)
	if configuredOk && reportedOk && configuredSignal == reportedSignal {
		return configured
	}

	return reported
}

// canonicalCapability returns a capability in upper case without the 'CAP_' prefix, so capabilities can be
// compared independently of their spelling: 'cap_net_admin', 'NET_ADMIN' and 'CAP_NET_ADMIN' are the same capability.
func canonicalCapability(capability string) string {
	return strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(capability)), "CAP_")
}

// canonicalCapabilities returns the capabilities in their canonical spelling and
// whether they contain all capabilities ('ALL').
func canonicalCapabilities(capabilities []string) (map[string]struct{}, bool) {
	canonical := make(map[string]struct{}, len(capabilities))
	all := false
	for _, capability := range capabilities {
		capability = canonicalCapability(capability)
		if capability == "ALL" {
			all = true
		}
		canonical[capability] = struct{}{}
	}

	return canonical, all
}

// configuredContainerCapabilities returns the capabilities of the 'capabilities' block.
// It returns false if the block is not set.
func configuredContainerCapabilities(d *schema.ResourceData) ([]string, []string, bool) {
	for _, rawCapabilities := range d.Get("capabilities").(*schema.Set).List() {
		capabilities, ok := rawCapabilities.(map[string]interface{})
		if !ok {
			continue
		}

		return stringSetToStringSlice(capabilities["add"].(*schema.Set)), stringSetToStringSlice(capabilities["drop"].(*schema.Set)), true
	}

	return nil, nil, false
}

// containerCapabilitiesForState returns the added and dropped capabilities for the 'capabilities' block.
// The engines report the capabilities in their own spelling: Docker adds the 'CAP_' prefix ('CAP_NET_ADMIN'
// for 'NET_ADMIN'), Podman removes it. The configured capabilities are kept if the reported ones only
// differ in their spelling.
func containerCapabilitiesForState(configuredAdd, configuredDrop, reportedAdd, reportedDrop []string) ([]string, []string) {
	if capabilitiesEqual(configuredAdd, reportedAdd) && capabilitiesEqual(configuredDrop, reportedDrop) {
		return configuredAdd, configuredDrop
	}

	return reportedAdd, reportedDrop
}

// capabilitiesEqual returns true if both lists contain the same capabilities, in any order and spelling.
func capabilitiesEqual(a, b []string) bool {
	canonicalA, _ := canonicalCapabilities(a)
	canonicalB, _ := canonicalCapabilities(b)
	if len(canonicalA) != len(canonicalB) {
		return false
	}
	for capability := range canonicalA {
		if _, ok := canonicalB[capability]; !ok {
			return false
		}
	}

	return true
}

// configuredContainerPorts returns those of the reported ports whose container port and protocol
// are configured. With 'publish_all_ports' the engine reports the ports it published on its own
// together with the configured ones.
func configuredContainerPorts(configured []interface{}, reported []interface{}) []interface{} {
	configuredKeys := make(map[string]struct{}, len(configured))
	for _, rawPort := range configured {
		if port, ok := rawPort.(map[string]interface{}); ok {
			configuredKeys[containerPortKey(port)] = struct{}{}
		}
	}

	ports := make([]interface{}, 0, len(reported))
	for _, rawPort := range reported {
		port, ok := rawPort.(map[string]interface{})
		if !ok {
			continue
		}
		if _, ok := configuredKeys[containerPortKey(port)]; ok {
			ports = append(ports, rawPort)
		}
	}

	return ports
}
