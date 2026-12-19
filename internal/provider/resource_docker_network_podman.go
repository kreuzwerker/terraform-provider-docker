package provider

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strings"

	"github.com/docker/docker/api/types/network"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// podmanNetworkOptionAliases maps the Docker spelling of a network driver option
// to the spelling Podman translates it to and reports when the network is inspected.
var podmanNetworkOptionAliases = map[string]string{
	"com.docker.network.driver.mtu": "mtu",
}

// podmanNetworkInterfaceOptions lists the driver options Podman turns into the interface of a network
// instead of an option, together with the drivers it does that for. Podman does not report them back.
var podmanNetworkInterfaceOptions = map[string][]string{
	"com.docker.network.bridge.name": {"bridge"},
	"parent":                         {"macvlan", "ipvlan"},
}

// podmanIgnoredNetworkOptions returns the configured driver options which Podman did not apply to the
// created network. The Docker compatible API of Podman only knows a few options and drops the others.
// It names at most one of them in the warning of its response, and none which does not fit the driver.
func podmanIgnoredNetworkOptions(configured map[string]interface{}, driver string, reported map[string]string) []string {
	ignored := make([]string, 0)

	for key := range configured {
		reportedKey := key
		if alias, isAlias := podmanNetworkOptionAliases[key]; isAlias {
			reportedKey = alias
		}
		if _, isReported := reported[reportedKey]; isReported {
			continue
		}

		isInterfaceOption := false
		for _, interfaceDriver := range podmanNetworkInterfaceOptions[key] {
			if interfaceDriver == driver {
				isInterfaceOption = true
				break
			}
		}
		if !isInterfaceOption {
			ignored = append(ignored, key)
		}
	}

	sort.Strings(ignored)

	return ignored
}

// podmanNetworkOptions returns the driver options of a network on Podman in the spelling of
// the configuration. Podman reports translated options with its own name (see podmanNetworkOptionAliases)
// and does not report options it maps to other settings or does not know at all,
// e.g. 'com.docker.network.bridge.name'. Those keep the configured value, as there is nothing to compare it to.
func podmanNetworkOptions(configured map[string]interface{}, reported map[string]string) map[string]string {
	options := make(map[string]string, len(reported))
	for key, value := range reported {
		options[key] = value
	}

	for key, rawValue := range configured {
		value, ok := rawValue.(string)
		if !ok {
			continue
		}

		if alias, isAlias := podmanNetworkOptionAliases[key]; isAlias {
			// a differing value is real drift and stays visible with the name podman reports
			if reportedValue, isReported := options[alias]; isReported && reportedValue == value {
				if _, aliasIsConfigured := configured[alias]; !aliasIsConfigured {
					delete(options, alias)
				}
				options[key] = value
			}
			continue
		}

		if _, isReported := options[key]; !isReported {
			options[key] = value
		}
	}

	return options
}

// podmanNetworkOptionsEquivalent returns true if the configured driver options describe
// the options in the state, regardless of the Docker or the Podman spelling of an option.
func podmanNetworkOptionsEquivalent(configured, state map[string]interface{}) bool {
	canonicalConfigured := canonicalPodmanNetworkOptions(configured)
	canonicalState := canonicalPodmanNetworkOptions(state)
	if len(canonicalConfigured) != len(canonicalState) {
		return false
	}

	for key, value := range canonicalConfigured {
		if stateValue, ok := canonicalState[key]; !ok || stateValue != value {
			return false
		}
	}

	return true
}

func canonicalPodmanNetworkOptions(options map[string]interface{}) map[string]string {
	canonical := make(map[string]string, len(options))
	for key, value := range options {
		if alias, isAlias := podmanNetworkOptionAliases[key]; isAlias {
			key = alias
		}
		canonical[key] = fmt.Sprintf("%v", value)
	}

	return canonical
}

// podmanIPAMConfigs completes the IPAM configuration Podman reports for a network with the
// settings Podman accepts but never reports: the IP range and the auxiliary addresses of a subnet.
// They are taken from the configured subnet, as there is nothing to compare them to.
func podmanIPAMConfigs(configured, reported []network.IPAMConfig) []network.IPAMConfig {
	ipamConfigs := make([]network.IPAMConfig, len(reported))
	for i, reportedConfig := range reported {
		ipamConfigs[i] = reportedConfig
		ipamConfigs[i].Gateway = podmanNetworkGateway(reportedConfig.Gateway)

		for _, configuredConfig := range configured {
			if !subnetsEqual(configuredConfig.Subnet, reportedConfig.Subnet) {
				continue
			}
			if reportedConfig.IPRange == "" {
				ipamConfigs[i].IPRange = configuredConfig.IPRange
			}
			if len(reportedConfig.AuxAddress) == 0 {
				ipamConfigs[i].AuxAddress = configuredConfig.AuxAddress
			}
			break
		}
	}

	return ipamConfigs
}

// podmanNetworkGateway returns the gateway Podman reports for a subnet. A subnet without a gateway,
// e.g. of an internal network of the CNI backend, is reported with the gateway '<nil>'.
func podmanNetworkGateway(reported string) string {
	if reported == "<nil>" {
		return ""
	}

	return reported
}

// podmanIPAMConfigsEquivalent returns true if the configured IPAM configuration describes the one in
// the state. In contrast to Docker, Podman always reports the gateway of a subnet, even if it was
// generated, and adds a generated subnet for an address family which is enabled but not configured.
// A subnet without a configured gateway only matches the gateway Podman generates for it. Any other
// gateway was set on purpose, e.g. by a previous configuration, and is a difference.
func podmanIPAMConfigsEquivalent(configured, state []network.IPAMConfig) bool {
	matched := make([]bool, len(state))
	configuredFamilies := make(map[bool]bool, 2)

	for _, configuredConfig := range configured {
		configuredFamilies[isIPv6Subnet(configuredConfig.Subnet)] = true

		stateIndex := -1
		for i, stateConfig := range state {
			if !matched[i] && subnetsEqual(configuredConfig.Subnet, stateConfig.Subnet) {
				stateIndex = i
				break
			}
		}
		if stateIndex < 0 {
			return false
		}
		matched[stateIndex] = true

		stateConfig := state[stateIndex]
		if configuredConfig.Gateway != "" {
			if !ipAddressesEqual(configuredConfig.Gateway, stateConfig.Gateway) {
				return false
			}
		} else if !isPodmanGeneratedGateway(stateConfig.Subnet, stateConfig.Gateway) {
			return false
		}
		if configuredConfig.IPRange != stateConfig.IPRange {
			return false
		}
		if !stringMapsEqual(configuredConfig.AuxAddress, stateConfig.AuxAddress) {
			return false
		}
	}

	// the remaining subnets are only fine if podman generated them
	for i, stateConfig := range state {
		if !matched[i] && configuredFamilies[isIPv6Subnet(stateConfig.Subnet)] {
			return false
		}
	}

	return true
}

// isPodmanGeneratedGateway returns true if the gateway is the one Podman generates for a subnet without
// a configured gateway: the first address of the subnet, or none at all.
func isPodmanGeneratedGateway(subnet, gateway string) bool {
	if gateway == "" {
		return true
	}

	_, network, err := net.ParseCIDR(subnet)
	if err != nil {
		// nothing to compare the gateway to
		return true
	}

	firstIP := make(net.IP, len(network.IP))
	copy(firstIP, network.IP)
	for i := len(firstIP) - 1; i >= 0; i-- {
		firstIP[i]++
		if firstIP[i] != 0 {
			break
		}
	}

	gatewayIP := net.ParseIP(gateway)

	return gatewayIP != nil && gatewayIP.Equal(firstIP)
}

// nonEmptyIPAMConfigs drops the IPAM configurations without any setting. While the diff is customized, the
// SDK reads a removed element of a set with nested maps as an additional, empty element of the new set.
func nonEmptyIPAMConfigs(ipamConfigs []network.IPAMConfig) []network.IPAMConfig {
	nonEmpty := make([]network.IPAMConfig, 0, len(ipamConfigs))
	for _, ipamConfig := range ipamConfigs {
		if ipamConfig.Subnet == "" && ipamConfig.IPRange == "" && ipamConfig.Gateway == "" && len(ipamConfig.AuxAddress) == 0 {
			continue
		}
		nonEmpty = append(nonEmpty, ipamConfig)
	}

	return nonEmpty
}

// hasIPv6Subnet returns true if one of the subnets of the IPAM configuration is an IPv6 subnet.
func hasIPv6Subnet(ipamConfigs []network.IPAMConfig) bool {
	for _, ipamConfig := range ipamConfigs {
		if isIPv6Subnet(ipamConfig.Subnet) {
			return true
		}
	}

	return false
}

func isIPv6Subnet(subnet string) bool {
	ip, _, err := net.ParseCIDR(subnet)
	if err != nil {
		return strings.Contains(subnet, ":")
	}

	return ip.To4() == nil
}

// subnetsEqual compares two subnets in CIDR form by the network they describe.
func subnetsEqual(a, b string) bool {
	if a == b {
		return true
	}

	_, networkA, errA := net.ParseCIDR(a)
	_, networkB, errB := net.ParseCIDR(b)
	if errA != nil || errB != nil {
		return false
	}

	return networkA.String() == networkB.String()
}

func ipAddressesEqual(a, b string) bool {
	if a == b {
		return true
	}

	ipA := net.ParseIP(a)
	ipB := net.ParseIP(b)

	return ipA != nil && ipB != nil && ipA.Equal(ipB)
}

func stringMapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}

	for key, value := range a {
		if otherValue, ok := b[key]; !ok || otherValue != value {
			return false
		}
	}

	return true
}

// podmanUnsupportedNetworkSetting returns the setting which makes a network a swarm-scoped one,
// which Podman cannot create: the 'overlay' driver and the ingress routing-mesh.
// It is empty if the network is not swarm-scoped.
func podmanUnsupportedNetworkSetting(driver string, ingress bool) string {
	if driver == "overlay" {
		return `driver = "overlay" of docker_network`
	}
	if ingress {
		return "ingress = true of docker_network"
	}

	return ""
}

// podmanIgnoredNetworkSettings returns the configured settings of a network which Podman accepts
// but silently ignores. They are kept in the state as configured, so they do not cause a diff.
func podmanIgnoredNetworkSettings(d *schema.ResourceData, ignoredOptions []string) []string {
	ignored := make([]string, 0)

	for _, option := range ignoredOptions {
		ignored = append(ignored, fmt.Sprintf("options[%q]", option))
	}

	if d.Get("attachable").(bool) {
		ignored = append(ignored, "attachable")
	}
	if ipamDriver := d.Get("ipam_driver").(string); ipamDriver != "" && ipamDriver != "default" {
		ignored = append(ignored, "ipam_driver")
	}
	if len(d.Get("ipam_options").(map[string]interface{})) > 0 {
		ignored = append(ignored, "ipam_options")
	}
	for _, ipamConfig := range ipamConfigSetToIpamConfigs(d.Get("ipam_config").(*schema.Set)) {
		if len(ipamConfig.AuxAddress) > 0 {
			ignored = append(ignored, "ipam_config.aux_address")
			break
		}
	}

	sort.Strings(ignored)

	return ignored
}

// podmanNetworkCreateWarnings returns the warnings for a network which was created on Podman.
// ignoredOptions are the driver options Podman did not apply, see podmanIgnoredNetworkOptions.
func podmanNetworkCreateWarnings(d *schema.ResourceData, ignoredOptions []string, createWarning string) diag.Diagnostics {
	var diags diag.Diagnostics

	// Podman only warns about one of the options it does not know, they are all part of the warning below
	if len(ignoredOptions) > 0 && strings.Contains(createWarning, "is not a recognized option") {
		createWarning = ""
	}

	if ignored := podmanIgnoredNetworkSettings(d, ignoredOptions); len(ignored) > 0 {
		diags = append(diags, diag.Diagnostic{
			Severity: diag.Warning,
			Summary:  "Network settings are ignored by Podman",
			Detail:   fmt.Sprintf("Podman does not support the following settings of the network '%s' and ignores them: %s", d.Get("name").(string), strings.Join(ignored, ", ")),
		})
	}
	if createWarning != "" {
		diags = append(diags, diag.Diagnostic{
			Severity: diag.Warning,
			Summary:  "Podman reported a warning while creating the network",
			Detail:   createWarning,
		})
	}

	return diags
}

// resourceDockerNetworkCustomizeDiff removes the diff of attributes for which Podman reports
// more than what was configured, although the configuration still describes the network: generated
// gateways and subnets in 'ipam_config' and the Podman spelling of translated 'options'.
// Without it, every such network would be replaced, e.g. after it was imported. Docker is not affected.
// Swarm-scoped networks are rejected on Podman, so they fail at plan time.
func resourceDockerNetworkCustomizeDiff(ctx context.Context, d *schema.ResourceDiff, meta interface{}) error {
	if subject := podmanUnsupportedNetworkSetting(d.Get("driver").(string), d.Get("ingress").(bool)); subject != "" {
		if err := podmanUnsupportedError(ctx, d, meta, subject, podmanNoSwarmModeReason); err != nil {
			return err
		}
	}

	// nothing to compare to if the network is about to be created
	if d.Id() == "" {
		return nil
	}

	ipamConfigChanged := d.HasChange("ipam_config") && d.NewValueKnown("ipam_config")
	optionsChanged := d.HasChange("options") && d.NewValueKnown("options")
	if !ipamConfigChanged && !optionsChanged {
		return nil
	}
	if !isPodman(ctx, d, meta) {
		return nil
	}

	if ipamConfigChanged {
		oldRaw, newRaw := d.GetChange("ipam_config")
		stateConfigs := nonEmptyIPAMConfigs(ipamConfigSetToIpamConfigs(oldRaw.(*schema.Set)))
		configuredConfigs := nonEmptyIPAMConfigs(ipamConfigSetToIpamConfigs(newRaw.(*schema.Set)))
		if podmanIPAMConfigsEquivalent(configuredConfigs, stateConfigs) {
			if err := d.Clear("ipam_config"); err != nil {
				return fmt.Errorf("failed to clear the diff of ipam_config: %w", err)
			}
		}
	}

	if optionsChanged {
		oldRaw, newRaw := d.GetChange("options")
		if podmanNetworkOptionsEquivalent(newRaw.(map[string]interface{}), oldRaw.(map[string]interface{})) {
			if err := d.Clear("options"); err != nil {
				return fmt.Errorf("failed to clear the diff of options: %w", err)
			}
		}
	}

	return nil
}
