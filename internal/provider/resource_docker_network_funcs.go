package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/retry"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

const (
	networkReadRefreshTimeout               = 30 * time.Second
	networkReadRefreshWaitBeforeRefreshes   = 5 * time.Second
	networkReadRefreshDelay                 = 2 * time.Second
	networkRemoveRefreshTimeout             = 30 * time.Second
	networkRemoveRefreshWaitBeforeRefreshes = 5 * time.Second
	networkRemoveRefreshDelay               = 2 * time.Second
)

func resourceDockerNetworkCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	client, err := meta.(*ProviderConfig).MakeClient(ctx, d)
	if err != nil {
		return diag.FromErr(fmt.Errorf("failed to create Docker client: %w", err))
	}

	if subject := podmanUnsupportedNetworkSetting(d.Get("driver").(string), d.Get("ingress").(bool)); subject != "" {
		if diags := podmanUnsupportedDiag(ctx, d, meta, subject, podmanNoSwarmModeReason); diags != nil {
			return diags
		}
	}

	createOpts := network.CreateOptions{}
	if v, ok := d.GetOk("labels"); ok {
		createOpts.Labels = labelSetToMap(v.(*schema.Set))
	}
	if v, ok := d.GetOk("driver"); ok {
		createOpts.Driver = v.(string)
	}
	if v, ok := d.GetOk("options"); ok {
		createOpts.Options = mapTypeMapValsToString(v.(map[string]interface{}))
	}
	if v, ok := d.GetOk("internal"); ok {
		createOpts.Internal = v.(bool)
	}
	if v, ok := d.GetOk("attachable"); ok {
		createOpts.Attachable = v.(bool)
	}
	if v, ok := d.GetOk("ingress"); ok {
		createOpts.Ingress = v.(bool)
	}
	if v, ok := d.GetOk("ipv6"); ok {
		enableIPv6 := v.(bool)
		createOpts.EnableIPv6 = &enableIPv6
	}

	ipamOpts := &network.IPAM{}
	ipamOptsSet := false
	if v, ok := d.GetOk("ipam_driver"); ok {
		ipamOpts.Driver = v.(string)
		ipamOptsSet = true
	}
	if v, ok := d.GetOk("ipam_config"); ok {
		ipamOpts.Config = ipamConfigSetToIpamConfigs(v.(*schema.Set))
		ipamOptsSet = true
	}
	if v, ok := d.GetOk("ipam_options"); ok {
		ipamOpts.Options = mapTypeMapValsToString(v.(map[string]interface{}))
		ipamOptsSet = true
	}

	if ipamOptsSet {
		createOpts.IPAM = ipamOpts
	}

	retNetwork, err := client.NetworkCreate(ctx, d.Get("name").(string), createOpts)
	if err != nil {
		return diag.Errorf("Unable to create network: %s", err)
	}

	d.SetId(retNetwork.ID)

	var diags diag.Diagnostics
	if isPodman(ctx, d, meta) {
		var ignoredOptions []string
		if configuredOptions := d.Get("options").(map[string]interface{}); len(configuredOptions) > 0 {
			// without the created network there is nothing to compare the options to
			if created, err := client.NetworkInspect(ctx, retNetwork.ID, network.InspectOptions{}); err == nil {
				ignoredOptions = podmanIgnoredNetworkOptions(configuredOptions, created.Driver, created.Options)
			}
		}
		diags = append(diags, podmanNetworkCreateWarnings(d, ignoredOptions, retNetwork.Warning)...)
	}

	return append(diags, resourceDockerNetworkRead(ctx, d, meta)...)
}

func resourceDockerNetworkRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	log.Printf("[INFO] Waiting for network: '%s' to expose all fields: max '%v seconds'", d.Id(), networkReadRefreshTimeout)

	client, err := meta.(*ProviderConfig).MakeClient(ctx, d)
	if err != nil {
		return diag.FromErr(fmt.Errorf("failed to create Docker client: %w", err))
	}

	stateConf := &retry.StateChangeConf{
		Pending:    []string{"pending"},
		Target:     []string{"all_fields", "removed"},
		Refresh:    resourceDockerNetworkReadRefreshFunc(ctx, d, meta, client),
		Timeout:    networkReadRefreshTimeout,
		MinTimeout: networkReadRefreshWaitBeforeRefreshes,
		Delay:      networkReadRefreshDelay,
	}

	// Wait, catching any errors
	_, err = stateConf.WaitForStateContext(ctx)
	if err != nil {
		return diag.FromErr(err)
	}

	return nil
}

func resourceDockerNetworkDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	log.Printf("[INFO] Waiting for network: '%s' to be removed: max '%v seconds'", d.Id(), networkRemoveRefreshTimeout)

	client, err := meta.(*ProviderConfig).MakeClient(ctx, d)
	if err != nil {
		return diag.FromErr(fmt.Errorf("failed to create Docker client: %w", err))
	}

	stateConf := &retry.StateChangeConf{
		Pending:    []string{"pending"},
		Target:     []string{"removed"},
		Refresh:    resourceDockerNetworkRemoveRefreshFunc(ctx, d, meta, client),
		Timeout:    networkRemoveRefreshTimeout,
		MinTimeout: networkRemoveRefreshWaitBeforeRefreshes,
		Delay:      networkRemoveRefreshDelay,
	}

	// Wait, catching any errors
	_, err = stateConf.WaitForStateContext(ctx)
	if err != nil {
		return diag.FromErr(err)
	}

	d.SetId("")
	return nil
}

func ipamConfigSetToIpamConfigs(ipamConfigSet *schema.Set) []network.IPAMConfig {
	ipamConfigs := make([]network.IPAMConfig, ipamConfigSet.Len())

	for i, ipamConfigInt := range ipamConfigSet.List() {
		ipamConfigRaw := ipamConfigInt.(map[string]interface{})

		ipamConfig := network.IPAMConfig{}
		ipamConfig.Subnet = ipamConfigRaw["subnet"].(string)
		ipamConfig.IPRange = ipamConfigRaw["ip_range"].(string)
		ipamConfig.Gateway = ipamConfigRaw["gateway"].(string)

		auxAddressRaw := ipamConfigRaw["aux_address"].(map[string]interface{})
		ipamConfig.AuxAddress = make(map[string]string, len(auxAddressRaw))
		for k, v := range auxAddressRaw {
			ipamConfig.AuxAddress[k] = v.(string)
		}

		ipamConfigs[i] = ipamConfig
	}

	return ipamConfigs
}

func resourceDockerNetworkReadRefreshFunc(ctx context.Context,
	d *schema.ResourceData, meta interface{}, client *client.Client) retry.StateRefreshFunc {
	return func() (interface{}, string, error) {
		networkID := d.Id()

		retNetwork, _, err := client.NetworkInspectWithRaw(ctx, networkID, network.InspectOptions{})
		if err != nil {
			if errdefs.IsNotFound(err) {
				log.Printf("[WARN] Network (%s) not found, removing from state", networkID)
				d.SetId("")
				return networkID, "removed", nil
			}
			return nil, "", fmt.Errorf("unable to inspect network %s: %w", networkID, err)
		}

		jsonObj, _ := json.MarshalIndent(retNetwork, "", "\t")
		log.Printf("[DEBUG] Docker network inspect: %s", jsonObj)

		enableIPv6 := retNetwork.EnableIPv6
		attachable := retNetwork.Attachable
		ingress := retNetwork.Ingress
		ipamDriver := retNetwork.IPAM.Driver
		ipamOptions := retNetwork.IPAM.Options
		ipamConfigs := retNetwork.IPAM.Config
		options := retNetwork.Options
		if isPodman(ctx, d, meta) {
			// Podman accepts but does not report the following settings, so they keep their configured value.
			// Otherwise, they would force the replacement of the network with every plan.
			configuredIpamConfigs := ipamConfigSetToIpamConfigs(d.Get("ipam_config").(*schema.Set))
			attachable = d.Get("attachable").(bool)
			ingress = d.Get("ingress").(bool)
			if v, ok := d.GetOk("ipam_driver"); ok {
				ipamDriver = v.(string)
			}
			// Podman only reports its own IPAM driver here, e.g. 'driver: host-local'
			ipamOptions = nil
			if v, ok := d.GetOk("ipam_options"); ok {
				ipamOptions = mapTypeMapValsToString(v.(map[string]interface{}))
			}
			// Podman enables IPv6 on its own as soon as the network has an IPv6 subnet
			if enableIPv6 && !d.Get("ipv6").(bool) && hasIPv6Subnet(configuredIpamConfigs) {
				enableIPv6 = false
			}
			ipamConfigs = podmanIPAMConfigs(configuredIpamConfigs, ipamConfigs)
			options = podmanNetworkOptions(d.Get("options").(map[string]interface{}), options)
		}

		d.Set("name", retNetwork.Name)
		d.Set("labels", mapToLabelSet(retNetwork.Labels))
		d.Set("driver", retNetwork.Driver)
		d.Set("internal", retNetwork.Internal)
		d.Set("attachable", attachable)
		d.Set("ingress", ingress)
		d.Set("ipv6", enableIPv6)
		d.Set("ipam_driver", ipamDriver)
		d.Set("ipam_options", ipamOptions)
		d.Set("scope", retNetwork.Scope)
		if retNetwork.Scope == "overlay" {
			if len(retNetwork.Options) != 0 {
				d.Set("options", options)
			} else {
				log.Printf("[DEBUG] options: %v not exposed", retNetwork.Options)
				return networkID, "pending", nil
			}
		} else {
			d.Set("options", options)
		}

		if err = d.Set("ipam_config", flattenIpamConfigSpec(ipamConfigs)); err != nil {
			log.Printf("[WARN] failed to set ipam config from API: %s", err)
		}

		log.Println("[DEBUG] all network fields exposed")
		return networkID, "all_fields", nil
	}
}

func resourceDockerNetworkRemoveRefreshFunc(ctx context.Context,
	d *schema.ResourceData, meta interface{}, client *client.Client) retry.StateRefreshFunc {
	return func() (interface{}, string, error) {
		networkID := d.Id()

		_, _, err := client.NetworkInspectWithRaw(ctx, networkID, network.InspectOptions{})
		if err != nil {
			log.Printf("[INFO] Network (%s) not found. Already removed", networkID)
			return networkID, "removed", nil
		}

		if err := client.NetworkRemove(ctx, networkID); err != nil {
			// Docker: 'has active endpoints', Podman: 'network is being used'
			if containsIgnorableErrorMessage(err.Error(), "has active endpoints", "network is being used") {
				return networkID, "pending", nil
			}
			return networkID, "other", err
		}

		return networkID, "removed", nil
	}
}
