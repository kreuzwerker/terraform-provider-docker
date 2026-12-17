package provider

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/user"
	"strconv"
	"strings"
	"time"

	"github.com/containerd/platforms"
	"github.com/docker/cli/opts"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/docker/go-connections/nat"
	"github.com/docker/go-units"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	specs "github.com/opencontainers/image-spec/specs-go/v1"
)

const (
	containerReadRefreshTimeoutMillisecondsDefault = 15000
	containerReadRefreshWaitBeforeRefreshes        = 100 * time.Millisecond
	containerReadRefreshDelay                      = 100 * time.Millisecond
)

var (
	errContainerFailedToBeInHealthyState = errors.New("container failed to be in healthy state")
)

func resolveUploadID(value, field string) (int, error) {
	if value == "" {
		return 0, nil
	}
	if id, err := strconv.Atoi(value); err == nil {
		return id, nil
	}

	var idString string
	if field == "group" {
		entry, err := user.LookupGroup(value)
		if err != nil {
			return 0, fmt.Errorf("could not resolve upload %s %q: %w", field, value, err)
		}
		idString = entry.Gid
	} else {
		entry, err := user.Lookup(value)
		if err != nil {
			return 0, fmt.Errorf("could not resolve upload %s %q: %w", field, value, err)
		}
		idString = entry.Uid
	}
	id, err := strconv.Atoi(idString)
	if err != nil {
		return 0, fmt.Errorf("could not resolve upload %s %q: %w", field, value, err)
	}
	return id, nil
}

// uploadTarName omits numeric IDs from tar name fields so Docker uses Uid/Gid.
func uploadTarName(value string) string {
	if _, err := strconv.Atoi(value); err == nil {
		return ""
	}
	return value
}

func resourceDockerContainerCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	client, err := meta.(*ProviderConfig).MakeClient(ctx, d)
	if err != nil {
		return diag.FromErr(fmt.Errorf("failed to create Docker client: %w", err))
	}
	authConfigs, err := meta.(*ProviderConfig).resolveRegistryAuth(d)
	if err != nil {
		return diag.FromErr(fmt.Errorf("failed to load registry auth: %w", err))
	}
	image := d.Get("image").(string)
	_, err = findImage(ctx, image, client, authConfigs, "")
	if err != nil {
		return diag.Errorf("Unable to create container with image %s: %s", image, err)
	}
	var stopTimeout *int
	if v, ok := d.GetOk("stop_timeout"); ok {
		tmp := v.(int)
		stopTimeout = &tmp
	}

	var platform *specs.Platform
	if v, ok := d.GetOk("platform"); ok {
		p, err := platforms.Parse(v.(string))
		if err != nil {
			return diag.FromErr(err)
		}
		platform = &p
	}

	config := &container.Config{
		Image:       image,
		Hostname:    d.Get("hostname").(string),
		Domainname:  d.Get("domainname").(string),
		Tty:         d.Get("tty").(bool),
		OpenStdin:   d.Get("stdin_open").(bool),
		StopSignal:  d.Get("stop_signal").(string),
		StopTimeout: stopTimeout,
	}

	if v, ok := d.GetOk("env"); ok {
		config.Env = stringSetToStringSlice(v.(*schema.Set))
	}

	if v, ok := d.GetOk("command"); ok {
		config.Cmd = stringListToStringSlice(v.([]interface{}))
		for _, v := range config.Cmd {
			if v == "" {
				return diag.Errorf("values for command may not be empty")
			}
		}
	}

	if v, ok := d.GetOk("entrypoint"); ok {
		config.Entrypoint = stringListToStringSlice(v.([]interface{}))
	}

	if v, ok := d.GetOk("user"); ok {
		config.User = v.(string)
	}

	exposedPorts := map[nat.Port]struct{}{}
	portBindings := map[nat.Port][]nat.PortBinding{}

	if v, ok := d.GetOk("ports"); ok {
		exposedPorts, portBindings = portSetToDockerPorts(v.([]interface{}))
	}
	if len(exposedPorts) != 0 {
		config.ExposedPorts = exposedPorts
	}
	if v, ok := d.GetOk("working_dir"); ok {
		config.WorkingDir = v.(string)
	}
	extraHosts := []string{}
	if v, ok := d.GetOk("host"); ok {
		extraHosts = extraHostsSetToContainerExtraHosts(v.(*schema.Set))
	}

	extraUlimits := []*units.Ulimit{}
	if v, ok := d.GetOk("ulimit"); ok {
		extraUlimits = ulimitsToDockerUlimits(v.(*schema.Set))
	}
	volumes := map[string]struct{}{}
	binds := []string{}
	volumesFrom := []string{}

	if v, ok := d.GetOk("volumes"); ok {
		volumes, binds, volumesFrom, err = volumeSetToDockerVolumes(v.(*schema.Set))
		if err != nil {
			return diag.Errorf("Unable to parse volumes: %s", err)
		}
	}
	if len(volumes) != 0 {
		config.Volumes = volumes
	}

	if v, ok := d.GetOk("labels"); ok {
		config.Labels = labelSetToMap(v.(*schema.Set))
	}

	if value, ok := d.GetOk("healthcheck"); ok {
		config.Healthcheck = &container.HealthConfig{}
		if len(value.([]interface{})) > 0 {
			for _, rawHealthCheck := range value.([]interface{}) {
				rawHealthCheck := rawHealthCheck.(map[string]interface{})
				if testCommand, ok := rawHealthCheck["test"]; ok {
					config.Healthcheck.Test = stringListToStringSlice(testCommand.([]interface{}))
				}
				if rawInterval, ok := rawHealthCheck["interval"]; ok {
					config.Healthcheck.Interval, _ = time.ParseDuration(rawInterval.(string))
				}
				if rawTimeout, ok := rawHealthCheck["timeout"]; ok {
					config.Healthcheck.Timeout, _ = time.ParseDuration(rawTimeout.(string))
				}
				if rawStartPeriod, ok := rawHealthCheck["start_period"]; ok {
					config.Healthcheck.StartPeriod, _ = time.ParseDuration(rawStartPeriod.(string))
				}
				if rawStartInterval, ok := rawHealthCheck["start_interval"]; ok {
					config.Healthcheck.StartInterval, _ = time.ParseDuration(rawStartInterval.(string))
				}
				if rawRetries, ok := rawHealthCheck["retries"]; ok {
					config.Healthcheck.Retries, _ = rawRetries.(int)
				}
			}
		}
	}

	mounts := []mount.Mount{}

	if value, ok := d.GetOk("mounts"); ok {
		for _, rawMount := range value.(*schema.Set).List() {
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

			// QF1003: could use tagged switch on mountType
			if mountType == mount.TypeBind { //nolint:staticcheck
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
			} else if mountType == mount.TypeVolume {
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
							if client.ClientVersion() >= "1.45" {
								if value, ok := rawVolumeOptions["subpath"]; ok {
									mountInstance.VolumeOptions.Subpath = value.(string)
								}
							} else {
								return diag.Errorf("Setting VolumeOptions.Subpath requires docker version 1.45 or higher")
							}
						}
					}
				}
			} else if mountType == mount.TypeTmpfs {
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

			mounts = append(mounts, mountInstance)
		}
	}

	hostConfig := &container.HostConfig{
		Privileged:      d.Get("privileged").(bool),
		PublishAllPorts: d.Get("publish_all_ports").(bool),
		RestartPolicy: container.RestartPolicy{
			Name:              container.RestartPolicyMode(d.Get("restart").(string)),
			MaximumRetryCount: d.Get("max_retry_count").(int),
		},
		Runtime:        d.Get("runtime").(string),
		Mounts:         mounts,
		AutoRemove:     d.Get("rm").(bool),
		ReadonlyRootfs: d.Get("read_only").(bool),
		LogConfig: container.LogConfig{
			Type: d.Get("log_driver").(string),
		},
	}

	if v, ok := d.GetOk("tmpfs"); ok {
		hostConfig.Tmpfs = mapTypeMapValsToString(v.(map[string]interface{}))
	}

	if len(portBindings) != 0 {
		hostConfig.PortBindings = portBindings
	}
	if len(extraHosts) != 0 {
		hostConfig.ExtraHosts = extraHosts
	}
	if len(binds) != 0 {
		hostConfig.Binds = binds
	}
	if len(volumesFrom) != 0 {
		hostConfig.VolumesFrom = volumesFrom
	}
	if len(extraUlimits) != 0 {
		hostConfig.Ulimits = extraUlimits
	}

	if v, ok := d.GetOk("capabilities"); ok {
		for _, capInt := range v.(*schema.Set).List() {
			capa := capInt.(map[string]interface{})
			hostConfig.CapAdd = stringSetToStringSlice(capa["add"].(*schema.Set))
			hostConfig.CapDrop = stringSetToStringSlice(capa["drop"].(*schema.Set))
			break
		}
	}

	if v, ok := d.GetOk("devices"); ok {
		hostConfig.Devices = deviceSetToDockerDevices(v.(*schema.Set))
	}
	if v, ok := d.GetOk("device_cgroup_rules"); ok {
		hostConfig.DeviceCgroupRules = stringSetToStringSlice(v.(*schema.Set))
	}
	if v, ok := d.GetOk("device_read_bps"); ok {
		hostConfig.BlkioDeviceReadBps = throttleDeviceSetToDockerThrottleDevices(v.(*schema.Set))
	}
	if v, ok := d.GetOk("device_read_iops"); ok {
		hostConfig.BlkioDeviceReadIOps = throttleDeviceSetToDockerThrottleDevices(v.(*schema.Set))
	}
	if v, ok := d.GetOk("device_write_bps"); ok {
		hostConfig.BlkioDeviceWriteBps = throttleDeviceSetToDockerThrottleDevices(v.(*schema.Set))
	}
	if v, ok := d.GetOk("device_write_iops"); ok {
		hostConfig.BlkioDeviceWriteIOps = throttleDeviceSetToDockerThrottleDevices(v.(*schema.Set))
	}

	if v, ok := d.GetOk("device_requests"); ok {
		hostConfig.DeviceRequests = deviceRequestsSetToDockerRequests(v.(*schema.Set))
	}

	if v, ok := d.GetOk("dns"); ok {
		hostConfig.DNS = stringSetToStringSlice(v.(*schema.Set))
	}

	if v, ok := d.GetOk("dns_opts"); ok {
		hostConfig.DNSOptions = stringSetToStringSlice(v.(*schema.Set))
	}

	if v, ok := d.GetOk("dns_search"); ok {
		hostConfig.DNSSearch = stringSetToStringSlice(v.(*schema.Set))
	}

	if v, ok := d.GetOk("security_opts"); ok {
		securityOpts, maskedPaths, readonlyPaths := parseSystemPaths(stringSetToStringSlice(v.(*schema.Set)))
		hostConfig.SecurityOpt = securityOpts
		hostConfig.MaskedPaths = maskedPaths
		hostConfig.ReadonlyPaths = readonlyPaths
	}

	if v, ok := d.GetOk("memory"); ok {
		hostConfig.Memory = int64(v.(int)) * 1024 * 1024
	}

	if v, ok := d.GetOk("memory_reservation"); ok {
		hostConfig.MemoryReservation = int64(v.(int)) * 1024 * 1024
	}

	if v, ok := d.GetOk("memory_swap"); ok {
		swap := int64(v.(int))
		if swap > 0 {
			swap = swap * 1024 * 1024
		}
		hostConfig.MemorySwap = swap
	}

	if v, ok := d.GetOk("shm_size"); ok {
		hostConfig.ShmSize = int64(v.(int)) * 1024 * 1024
	}

	if v, ok := d.GetOk("cpus"); ok {
		nanocpus, err := opts.ParseCPUs(v.(string))
		if err != nil {
			return diag.Errorf("Error setting cpus: %s", err)
		}

		hostConfig.NanoCPUs = nanocpus

		if _, ook := d.GetOk("cpu_period"); ook {
			log.Printf("[WARN] Value for cpus is set, ignore cpu_period setting")
		}

		if _, ook := d.GetOk("cpu_quota"); ook {
			log.Printf("[WARN] Value for cpus is set, ignore cpu_quota setting")
		}
	} else {
		if vv, ook := d.GetOk("cpu_period"); ook {
			hostConfig.CPUPeriod = int64(vv.(int))
		}

		if vv, ook := d.GetOk("cpu_quota"); ook {
			hostConfig.CPUQuota = int64(vv.(int))
		}
	}

	if v, ok := d.GetOk("cpu_shares"); ok {
		hostConfig.CPUShares = int64(v.(int))
	}

	if v, ok := d.GetOk("cpu_set"); ok {
		hostConfig.CpusetCpus = v.(string)
	}

	if v, ok := d.GetOk("log_opts"); ok {
		hostConfig.LogConfig.Config = mapTypeMapValsToString(v.(map[string]interface{}))
	}

	networkingConfig := &network.NetworkingConfig{}
	if v, ok := d.GetOk("network_mode"); ok {
		// if the client OS is any other than Linux and the value is "bridge", print a warning
		info, _ := client.Info(ctx)
		if v.(string) == "bridge" && !strings.Contains(info.OSType, "linux") {
			log.Printf("[WARN] You are using a non-Linux host OS, but the network_mode is set to 'bridge'. This may not work as expected. Please set the network_mode explicitly to 'nat' or another appropriate value for your host OS.")
		}
		hostConfig.NetworkMode = container.NetworkMode(v.(string))
	}

	if v, ok := d.GetOk("userns_mode"); ok {
		hostConfig.UsernsMode = container.UsernsMode(v.(string))
	}
	if v, ok := d.GetOk("pid_mode"); ok {
		hostConfig.PidMode = container.PidMode(v.(string))
	}

	if v, ok := d.GetOk("sysctls"); ok {
		hostConfig.Sysctls = mapTypeMapValsToString(v.(map[string]interface{}))
	}
	if v, ok := d.GetOk("ipc_mode"); ok {
		hostConfig.IpcMode = container.IpcMode(v.(string))
	}
	if v, ok := d.GetOk("group_add"); ok {
		hostConfig.GroupAdd = stringSetToStringSlice(v.(*schema.Set))
	}
	if v, ok := d.GetOk("gpus"); ok {
		if client.ClientVersion() >= "1.40" {
			deviceRequests, err := expandGPUDeviceRequests(v.(string))
			if err != nil {
				return diag.Errorf("Error setting gpus: %s", err)
			}
			hostConfig.DeviceRequests = deviceRequests
		} else {
			log.Printf("[WARN] GPU support requires docker version 1.40 or higher")
		}
	}

	if v, ok := d.GetOk("cgroupns_mode"); ok {
		if client.ClientVersion() >= "1.41" {
			cgroupnsMode := container.CgroupnsMode(v.(string))
			if !cgroupnsMode.Valid() {
				return diag.Errorf("cgroupns_mode: invalid CGROUP mode, must be either 'private', 'host' or empty")
			} else {
				hostConfig.CgroupnsMode = cgroupnsMode
			}
		} else {
			log.Printf("[WARN] cgroupns_mode requires docker version 1.41 or higher")
		}
	}

	if v, ok := d.GetOk("cgroup_parent"); ok {
		hostConfig.CgroupParent = v.(string)
	}

	init := d.Get("init").(bool)
	hostConfig.Init = &init

	if v, ok := d.GetOk("storage_opts"); ok {
		hostConfig.StorageOpt = mapTypeMapValsToString(v.(map[string]interface{}))
	}

	var retContainer container.CreateResponse

	if retContainer, err = client.ContainerCreate(ctx, config, hostConfig, networkingConfig, platform, d.Get("name").(string)); err != nil {
		return diag.Errorf("Unable to create container: %s", err)
	}
	log.Printf("[INFO] retContainer %#v", retContainer)
	d.SetId(retContainer.ID)

	// But overwrite them with the future ones, if set
	if v, ok := d.GetOk("networks_advanced"); ok {
		if err := client.NetworkDisconnect(ctx, "bridge", retContainer.ID, false); err != nil {
			if !containsIgnorableErrorMessage(err.Error(), "is not connected to the network bridge") {
				return diag.Errorf("Unable to disconnect the default network: %s", err)
			}
		}

		for _, rawNetwork := range v.(*schema.Set).List() {
			networkID := rawNetwork.(map[string]interface{})["name"].(string)

			endpointConfig := &network.EndpointSettings{}
			endpointIPAMConfig := &network.EndpointIPAMConfig{}
			if v, ok := rawNetwork.(map[string]interface{})["aliases"]; ok {
				endpointConfig.Aliases = stringSetToStringSlice(v.(*schema.Set))
			}
			if v, ok := rawNetwork.(map[string]interface{})["ipv4_address"]; ok {
				endpointIPAMConfig.IPv4Address = v.(string)
			}
			if v, ok := rawNetwork.(map[string]interface{})["ipv6_address"]; ok {
				endpointIPAMConfig.IPv6Address = v.(string)
			}
			if v, ok := rawNetwork.(map[string]interface{})["link_local_ips"]; ok {
				endpointIPAMConfig.LinkLocalIPs = stringSetToStringSlice(v.(*schema.Set))
			}
			endpointConfig.IPAMConfig = endpointIPAMConfig

			if v, ok := rawNetwork.(map[string]interface{})["mac_address"]; ok {
				endpointConfig.MacAddress = v.(string)
			}
			if v, ok := rawNetwork.(map[string]interface{})["driver_opts"]; ok {
				endpointConfig.DriverOpts = stringSetToMapStringString(v.(*schema.Set))
			}
			if v, ok := rawNetwork.(map[string]interface{})["gw_priority"]; ok {
				endpointConfig.GwPriority = v.(int)
			}

			if err := client.NetworkConnect(ctx, networkID, retContainer.ID, endpointConfig); err != nil {
				return diag.Errorf("Unable to connect to network '%s': %s", networkID, err)
			}
		}
	}

	if v, ok := d.GetOk("upload"); ok {

		var mode int64
		for _, upload := range v.(*schema.Set).List() {
			content := upload.(map[string]interface{})["content"].(string)
			contentBase64 := upload.(map[string]interface{})["content_base64"].(string)
			source := upload.(map[string]interface{})["source"].(string)

			testParams := []string{content, contentBase64, source}
			setParams := 0
			for _, v := range testParams {
				if v != "" {
					setParams++
				}
			}

			if setParams == 0 {
				return diag.Errorf("error with upload content: one of 'content', 'content_base64', or 'source' must be set")
			}
			if setParams > 1 {
				return diag.Errorf("error with upload content: only one of 'content', 'content_base64', or 'source' can be set")
			}

			var contentToUpload string
			if content != "" {
				contentToUpload = content
			}
			if contentBase64 != "" {
				decoded, _ := base64.StdEncoding.DecodeString(contentBase64)
				contentToUpload = string(decoded)
			}
			if source != "" {
				sourceContent, err := os.ReadFile(source)
				if err != nil {
					return diag.Errorf("could not read file: %s", err)
				}
				contentToUpload = string(sourceContent)
			}
			file := upload.(map[string]interface{})["file"].(string)
			executable := upload.(map[string]interface{})["executable"].(bool)
			permission := upload.(map[string]interface{})["permissions"].(string)
			owner := upload.(map[string]interface{})["owner"].(string)
			group := upload.(map[string]interface{})["group"].(string)
			ownerID, err := resolveUploadID(owner, "owner")
			if err != nil {
				return diag.FromErr(err)
			}
			groupID, err := resolveUploadID(group, "group")
			if err != nil {
				return diag.FromErr(err)
			}

			buf := new(bytes.Buffer)
			tw := tar.NewWriter(buf)
			if permission != "" {
				mode, err = strconv.ParseInt(permission, 8, 32)
				if err != nil {
					return diag.Errorf("Error parsing permission: %s", err)
				}
			} else if executable {
				mode = 0o744
			} else {
				mode = 0o644
			}
			hdr := &tar.Header{
				Name:    file,
				Mode:    mode,
				Size:    int64(len(contentToUpload)),
				ModTime: time.Now(),
				Uname:   uploadTarName(owner),
				Gname:   uploadTarName(group),
				Uid:     ownerID,
				Gid:     groupID,
			}
			if err := tw.WriteHeader(hdr); err != nil {
				return diag.Errorf("Error creating tar archive: %s", err)
			}
			if _, err := tw.Write([]byte(contentToUpload)); err != nil {
				return diag.Errorf("Error creating tar archive: %s", err)
			}
			if err := tw.Close(); err != nil {
				return diag.Errorf("Error creating tar archive: %s", err)
			}

			dstPath := "/"
			uploadContent := bytes.NewReader(buf.Bytes())
			options := container.CopyToContainerOptions{
				CopyUIDGID: owner != "" || group != "",
			}
			if err := client.CopyToContainer(ctx, retContainer.ID, dstPath, uploadContent, options); err != nil {
				return diag.Errorf("Unable to upload volume content: %s", err)
			}
		}
	}

	if d.Get("start").(bool) {
		options := container.StartOptions{}
		if err := client.ContainerStart(ctx, retContainer.ID, options); err != nil {
			return diag.Errorf("Unable to start container: %s", err)
		}

		if d.Get("wait").(bool) {
			waitForHealthyState := func(result chan<- error) {
				for {
					infos, err := client.ContainerInspect(ctx, retContainer.ID)
					if err != nil {
						result <- fmt.Errorf("error inspecting container state: %s", err)
					}

					if infos.ContainerJSONBase == nil || infos.ContainerJSONBase.State == nil || infos.ContainerJSONBase.State.Health == nil { //nolint:staticcheck
						result <- fmt.Errorf("you have supplied a 'wait' argument, but the container does not have a healthcheck defined. Please remove the 'wait' argument or add a 'healthcheck' attribute")
						break
					}

					if infos.ContainerJSONBase.State.Health.Status == types.Healthy { //nolint:staticcheck
						log.Printf("[DEBUG] container state is healthy")
						result <- nil
						break
					}
					log.Printf("[DEBUG] waiting for container healthy state")
					time.Sleep(time.Second)
				}
				result <- nil
			}

			ctx, cancel := context.WithTimeout(ctx, time.Duration(d.Get("wait_timeout").(int))*time.Second)
			defer cancel()
			result := make(chan error, 1)
			go waitForHealthyState(result)
			select {
			case <-ctx.Done():
				log.Printf("[ERROR] Container %s failed to be in healthy state in time", retContainer.ID)
				return diag.FromErr(errContainerFailedToBeInHealthyState)

			case err := <-result:
				if err != nil {
					return diag.FromErr(err)
				}
			}
		}
	}

	if d.Get("attach").(bool) {
		var b bytes.Buffer
		logsDone := make(chan error, 1)
		if d.Get("logs").(bool) {
			go func() {
				reader, err := client.ContainerLogs(ctx, retContainer.ID, container.LogsOptions{
					ShowStdout: true,
					ShowStderr: true,
					Follow:     true,
					Timestamps: false,
				})
				if err != nil {
					logsDone <- fmt.Errorf("unable to read container logs: %w", err)
					return
				}
				defer reader.Close() //nolint:errcheck

				if err := copyContainerLogs(&b, reader, d.Get("tty").(bool)); err != nil {
					logsDone <- fmt.Errorf("unable to copy container logs: %w", err)
					return
				}

				logsDone <- nil
			}()
		}

		attachCh, errAttachCh := client.ContainerWait(ctx, retContainer.ID, container.WaitConditionNotRunning)
		select {
		case err := <-errAttachCh:
			if err != nil {
				return diag.Errorf("Unable to wait container end of execution: %s", err)
			}
		case <-attachCh:
			if d.Get("logs").(bool) {
				if err := <-logsDone; err != nil {
					return diag.FromErr(err)
				}
				d.Set("container_logs", b.String())
			}
		}
	}

	return resourceDockerContainerRead(ctx, d, meta)
}

func copyContainerLogs(dst io.Writer, reader io.Reader, tty bool) error {
	if tty {
		_, err := io.Copy(dst, reader)
		return err
	}

	_, err := stdcopy.StdCopy(dst, dst, reader)
	return err
}

// parseSystemPaths checks if `systempaths=unconfined` security option is set,
// and returns the `MaskedPaths` and `ReadonlyPaths` accordingly. An updated
// list of security options is returned with this option removed, because the
// `unconfined` option is handled client-side, and should not be sent to the
// daemon.
func parseSystemPaths(securityOpts []string) (filtered, maskedPaths, readonlyPaths []string) {
	filtered = securityOpts[:0]
	for _, opt := range securityOpts {
		if opt == "systempaths=unconfined" {
			maskedPaths = []string{}
			readonlyPaths = []string{}
		} else {
			filtered = append(filtered, opt)
		}
	}

	return filtered, maskedPaths, readonlyPaths
}

func normalizeGPUOptionString(value string) string {
	normalized := strings.TrimSpace(value)
	for len(normalized) >= 2 {
		if (strings.HasPrefix(normalized, "\"") && strings.HasSuffix(normalized, "\"")) ||
			(strings.HasPrefix(normalized, "'") && strings.HasSuffix(normalized, "'")) {
			normalized = strings.TrimSpace(normalized[1 : len(normalized)-1])
			continue
		}

		break
	}

	return normalized
}

// expandGPUDeviceRequests turns the gpus attribute into device requests,
// like docker run --gpus.
func expandGPUDeviceRequests(value string) ([]container.DeviceRequest, error) {
	value = normalizeGPUOptionString(value)
	// GpuOpts.Set reads its argument as CSV, so device=0,2 would become the
	// fields device=0 and 2, and the 2 would be read as a count. Quote a list
	// of device IDs to keep it in one field, like docker run --gpus '"device=0,2"'.
	if ids, ok := strings.CutPrefix(value, "device="); ok && strings.Contains(ids, ",") && !strings.ContainsAny(ids, "=\"") {
		value = "\"" + value + "\""
	}

	var gpu opts.GpuOpts
	if err := gpu.Set(value); err != nil {
		return nil, err
	}

	return gpu.Value(), nil
}

func flattenGPUsFromDeviceRequests(deviceRequests []container.DeviceRequest) (string, bool) {
	if len(deviceRequests) == 0 {
		return "", true
	}

	if len(deviceRequests) != 1 {
		return "", false
	}

	deviceRequest := deviceRequests[0]

	if len(deviceRequest.DeviceIDs) != 0 {
		return fmt.Sprintf("device=%s", strings.Join(deviceRequest.DeviceIDs, ",")), true
	}

	if deviceRequest.Count != -1 {
		return "", false
	}

	for _, capabilities := range deviceRequest.Capabilities {
		for _, capability := range capabilities {
			if strings.EqualFold(capability, "gpu") {
				return "all", true
			}
		}
	}

	return "", false
}

func resourceDockerContainerImport(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
	// These controls express provider policy, not daemon configuration. Adopt
	// their canonical defaults before Read handles the observed running state.
	containerSchema := resourceDockerContainer().Schema
	for _, name := range []string{"attach", "container_read_refresh_timeout_milliseconds", "logs", "must_run", "remove_volumes", "start", "wait", "wait_timeout"} {
		value, err := containerSchema[name].DefaultValue()
		if err != nil {
			return nil, fmt.Errorf("read imported container control default %s: %w", name, err)
		}
		if err := d.Set(name, value); err != nil {
			return nil, fmt.Errorf("set imported container control default %s: %w", name, err)
		}
	}
	if diagnostics := resourceDockerContainerReadState(ctx, d, meta, true); diagnostics.HasError() {
		return nil, fmt.Errorf("read imported Docker container: %v", diagnostics)
	}
	if d.Id() == "" {
		return nil, fmt.Errorf("Docker container to import does not exist")
	}
	return []*schema.ResourceData{d}, nil
}

func resourceDockerContainerRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	return resourceDockerContainerReadState(ctx, d, meta, false)
}

func resourceDockerContainerReadState(ctx context.Context, d *schema.ResourceData, meta interface{}, importing bool) diag.Diagnostics {
	containerReadRefreshTimeoutMilliseconds := d.Get("container_read_refresh_timeout_milliseconds").(int)
	// Ensure the timeout can never be 0, the default integer value.
	// This also ensures imported resources will get the default of 15 seconds
	if containerReadRefreshTimeoutMilliseconds == 0 {
		containerReadRefreshTimeoutMilliseconds = containerReadRefreshTimeoutMillisecondsDefault
	}
	log.Printf("[INFO] Waiting for container: '%s' to run: max '%v seconds'", d.Id(), containerReadRefreshTimeoutMilliseconds/1000)
	client, err := meta.(*ProviderConfig).MakeClient(ctx, d)
	if err != nil {
		return diag.FromErr(fmt.Errorf("failed to create Docker client: %w", err))
	}

	// First checking if container exists, for this we iterate over all containers
	// Using ContainerInspect directly would return error if container does not exist, but also for other errors (e.g. permission denied)
	apiContainer, err := fetchDockerContainer(ctx, d.Id(), client)
	if err != nil {
		return diag.FromErr(err)
	}
	if apiContainer == nil {
		// This container doesn't exist anymore
		d.SetId("")
		return nil
	}

	container, err := client.ContainerInspect(ctx, d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	jsonObj, _ := json.MarshalIndent(container, "", "\t")
	log.Printf("[DEBUG] Docker container inspect from stateFunc: %s", jsonObj)

	// Read Network Settings
	if container.NetworkSettings != nil {
		d.Set("bridge", container.NetworkSettings.Bridge)
		// Imported attachments use daemon identities; configured refresh retains
		// the user's network names and leaves dynamically assigned endpoint fields alone.
		if importing {
			if err := d.Set("networks_advanced", flattenContainerNetworksAdvanced(container.NetworkSettings.Networks)); err != nil {
				return diag.FromErr(err)
			}
		}
		// if the container exited, NetworkSettings.Ports is nil
		// if we do not need to start the container (must_run is false), we simply do not set the ports with the empty value
		// That way we can mitigate the bug from https://github.com/kreuzwerker/terraform-provider-docker/issues/77
		if container.State.Running || d.Get("must_run").(bool) {
			if _, ok := d.GetOk("ports"); importing || ok {
				if err := d.Set("ports", flattenContainerPorts(container.NetworkSettings.Ports)); err != nil {
					if importing {
						return diag.FromErr(err)
					}
					log.Printf("[WARN] failed to set ports from API: %s", err)
				}
			}
		}
		if err := d.Set("network_data", flattenContainerNetworks(container.NetworkSettings)); err != nil {
			log.Printf("[WARN] failed to set network settings from API: %s", err)
		}
	}

	// Check if container is stopped when it should be running
	// If container is stopped and must_run is true in config, set must_run to false in state
	// This creates a state drift that Terraform will detect and trigger an update
	if !container.State.Running {
		d.Set("exit_code", container.State.ExitCode)

		// If must_run is configured as true but container is stopped, set it to false in state
		// This will show as a change in terraform plan and trigger Update on apply
		if d.Get("must_run").(bool) {
			log.Printf("[WARN] Container %s is stopped but must_run is configured as true. Setting must_run to false in state to trigger update.", container.ID)
			d.Set("must_run", false)
		}
	}

	// TODO all the other attributes
	d.SetId(container.ID)
	d.Set("name", strings.TrimLeft(container.Name, "/")) // api prefixes with '/' ...
	d.Set("rm", container.HostConfig.AutoRemove)
	d.Set("read_only", container.HostConfig.ReadonlyRootfs)
	// "start" can't be imported
	// attach
	// logs
	// "must_run" can't be imported
	// container_logs

	// get image value from plan. If it begins with sha256: then we need to use {{ .Image }} value
	//  If not, we can use Config.Image
	// See https://github.com/kreuzwerker/terraform-provider-docker/issues/426#issuecomment-2828954974 for more details
	imageValue := d.Get("image").(string)
	if strings.HasPrefix(imageValue, "sha256:") {
		d.Set("image", container.Image)
	} else {
		d.Set("image", container.Config.Image)
	}

	d.Set("hostname", container.Config.Hostname)
	d.Set("domainname", container.Config.Domainname)
	d.Set("command", container.Config.Cmd)
	d.Set("entrypoint", container.Config.Entrypoint)
	d.Set("user", container.Config.User)
	d.Set("dns", container.HostConfig.DNS)
	d.Set("dns_opts", container.HostConfig.DNSOptions)
	d.Set("security_opts", container.HostConfig.SecurityOpt)
	d.Set("dns_search", container.HostConfig.DNSSearch)
	d.Set("publish_all_ports", container.HostConfig.PublishAllPorts)
	d.Set("restart", container.HostConfig.RestartPolicy.Name)
	d.Set("max_retry_count", container.HostConfig.RestartPolicy.MaximumRetryCount)

	// From what I can tell Init being nullable is only for container creation to allow
	// dockerd to default it to the daemons own default settings. So this != nil
	// check is most likely not ever going to fail. In the event that it does the
	// "init" value will be set to false as there isn't much else we can do about it.
	if container.HostConfig.Init != nil {
		d.Set("init", *container.HostConfig.Init)
	} else {
		d.Set("init", false)
	}
	d.Set("working_dir", container.Config.WorkingDir)
	if len(container.HostConfig.CapAdd) > 0 || len(container.HostConfig.CapDrop) > 0 {
		// TODO implement DiffSuppressFunc
		d.Set("capabilities", []interface{}{
			map[string]interface{}{
				"add":  container.HostConfig.CapAdd,
				"drop": container.HostConfig.CapDrop,
			},
		})
	}
	d.Set("runtime", container.HostConfig.Runtime)
	d.Set("platform", container.Platform)
	d.Set("mounts", getDockerContainerMounts(container))
	// volumes
	d.Set("tmpfs", container.HostConfig.Tmpfs)
	if err := d.Set("host", flattenExtraHosts(container.HostConfig.ExtraHosts)); err != nil {
		log.Printf("[WARN] failed to set container hostconfig extrahosts from API: %s", err)
	}
	if _, ok := d.GetOk("ulimit"); ok {
		if err = d.Set("ulimit", flattenUlimits(container.HostConfig.Ulimits)); err != nil {
			log.Printf("[WARN] failed to set container hostconfig  ulimits from API: %s", err)
		}
	}

	// We decided not to set the environment variables and labels
	// because they are taken over from the Docker image and aren't scalar
	// so it's difficult to treat them well.
	// For detail, please see the following URLs.
	// https://github.com/terraform-providers/terraform-provider-docker/issues/242
	// https://github.com/terraform-providers/terraform-provider-docker/pull/269
	if importing {
		image, err := client.ImageInspect(ctx, container.Image)
		if err != nil {
			return diag.FromErr(fmt.Errorf("inspect imported container image defaults: %w", err))
		}
		// Preserve the daemon's stop grace as an explicit deletion policy. It is
		// not refreshed later, just like a configured destroy_grace_seconds.
		grace := 10
		if image.Os == "windows" {
			grace = 30
		} else if image.Os != "linux" {
			return diag.Errorf("cannot derive imported stop grace for image OS %q", image.Os)
		}
		if container.Config.StopTimeout != nil {
			grace = *container.Config.StopTimeout
		}
		if grace < 0 {
			return diag.Errorf("indefinite container stop timeout cannot be represented by destroy_grace_seconds")
		}
		if err := d.Set("destroy_grace_seconds", grace); err != nil {
			return diag.FromErr(err)
		}
		labels := make(map[string]string)
		for key, value := range container.Config.Labels {
			defaultValue, inherited := "", false
			if image.Config != nil {
				defaultValue, inherited = image.Config.Labels[key]
			}
			if !inherited || defaultValue != value {
				labels[key] = value
			}
		}
		if err := d.Set("labels", mapToLabelSet(labels)); err != nil {
			return diag.FromErr(err)
		}
		defaults := make(map[string]string)
		if image.Config != nil {
			for _, entry := range image.Config.Env {
				key, value, _ := strings.Cut(entry, "=")
				defaults[key] = value
			}
		}
		var overrides []string
		for _, entry := range container.Config.Env {
			key, value, _ := strings.Cut(entry, "=")
			if defaultValue, exists := defaults[key]; !exists || defaultValue != value {
				overrides = append(overrides, entry)
			}
		}
		if err := d.Set("env", overrides); err != nil {
			return diag.FromErr(err)
		}
		if err := d.Set("log_opts", container.HostConfig.LogConfig.Config); err != nil {
			return diag.FromErr(err)
		}
	}

	d.Set("privileged", container.HostConfig.Privileged)
	if _, hasDevices := d.GetOk("devices"); hasDevices {
		if err = d.Set("devices", flattenDevices(container.HostConfig.Devices, d.Get("devices").(*schema.Set))); err != nil {
			log.Printf("[WARN] failed to set container hostconfig devices from API: %s", err)
		}
	}
	if err = d.Set("device_cgroup_rules", flattenDeviceCgroupRules(container.HostConfig.DeviceCgroupRules)); err != nil {
		log.Printf("[WARN] failed to set container hostconfig device_cgroup_rules from API: %s", err)
	}
	if err = d.Set("device_read_bps", flattenThrottleDevices("device_read_bps", container.HostConfig.BlkioDeviceReadBps)); err != nil {
		log.Printf("[WARN] failed to set container hostconfig blkio device_read_bps from API: %s", err)
	}
	if err = d.Set("device_read_iops", flattenThrottleDevices("device_read_iops", container.HostConfig.BlkioDeviceReadIOps)); err != nil {
		log.Printf("[WARN] failed to set container hostconfig blkio device_read_iops from API: %s", err)
	}
	if err = d.Set("device_write_bps", flattenThrottleDevices("device_write_bps", container.HostConfig.BlkioDeviceWriteBps)); err != nil {
		log.Printf("[WARN] failed to set container hostconfig blkio device_write_bps from API: %s", err)
	}
	if err = d.Set("device_write_iops", flattenThrottleDevices("device_write_iops", container.HostConfig.BlkioDeviceWriteIOps)); err != nil {
		log.Printf("[WARN] failed to set container hostconfig blkio device_write_iops from API: %s", err)
	}
	// Handle device_requests and gpus reconstruction only when configured.
	if _, hasGpus := d.GetOk("gpus"); hasGpus {
		gpusValue, canRepresent := flattenGPUsFromDeviceRequests(container.HostConfig.DeviceRequests)
		if canRepresent {
			d.Set("gpus", gpusValue)
		} else {
			log.Printf("[WARN] container has device requests that cannot be represented by the gpus attribute; preserving configured value")
		}
	} else if _, hasDeviceRequests := d.GetOk("device_requests"); hasDeviceRequests {
		if err = d.Set("device_requests", flattenDeviceRequests(container.HostConfig.DeviceRequests)); err != nil {
			log.Printf("[WARN] failed to set container hostconfig device_requests from API: %s", err)
		}
	}
	// A configured or imported deletion policy is not refreshed from the daemon.
	d.Set("memory", container.HostConfig.Memory/1024/1024)

	if container.HostConfig.MemoryReservation > 0 {
		d.Set("memory_reservation", container.HostConfig.MemoryReservation/1024/1024)
	} else {
		d.Set("memory_reservation", container.HostConfig.MemoryReservation)
	}

	if container.HostConfig.MemorySwap > 0 {
		d.Set("memory_swap", container.HostConfig.MemorySwap/1024/1024)
	} else {
		d.Set("memory_swap", container.HostConfig.MemorySwap)
	}
	d.Set("shm_size", container.HostConfig.ShmSize/1024/1024)
	if container.HostConfig.NanoCPUs > 0 {
		d.Set("cpus", nanoInt64ToDecimalString(container.HostConfig.NanoCPUs))
	}
	d.Set("cpu_shares", container.HostConfig.CPUShares)
	d.Set("cpu_set", container.HostConfig.CpusetCpus)
	d.Set("log_driver", container.HostConfig.LogConfig.Type)
	d.Set("log_opts", containerLogOptsForState(d, container.HostConfig.LogConfig.Config))
	d.Set("storage_opts", container.HostConfig.StorageOpt)
	d.Set("network_mode", container.HostConfig.NetworkMode)
	if _, ok := d.GetOk("pid_mode"); ok {
		d.Set("pid_mode", container.HostConfig.PidMode)
	}
	d.Set("userns_mode", container.HostConfig.UsernsMode)
	// "upload" can't be imported
	if container.Config.Healthcheck != nil {
		d.Set("healthcheck", []interface{}{
			map[string]interface{}{
				"test":           container.Config.Healthcheck.Test,
				"interval":       container.Config.Healthcheck.Interval.String(),
				"timeout":        container.Config.Healthcheck.Timeout.String(),
				"start_period":   container.Config.Healthcheck.StartPeriod.String(),
				"start_interval": container.Config.Healthcheck.StartInterval.String(),
				"retries":        container.Config.Healthcheck.Retries,
			},
		})
	}
	d.Set("sysctls", container.HostConfig.Sysctls)
	d.Set("ipc_mode", container.HostConfig.IpcMode)
	d.Set("group_add", container.HostConfig.GroupAdd)
	d.Set("tty", container.Config.Tty)
	d.Set("stdin_open", container.Config.OpenStdin)
	d.Set("stop_signal", container.Config.StopSignal)
	d.Set("stop_timeout", container.Config.StopTimeout)

	return nil
}

func containerLogOptsForState(d *schema.ResourceData, containerLogOpts map[string]string) map[string]string {
	if _, ok := d.GetOk("log_opts"); ok {
		return containerLogOpts
	}

	return nil
}

func resourceDockerContainerUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	client, err := meta.(*ProviderConfig).MakeClient(ctx, d)
	if err != nil {
		return diag.FromErr(fmt.Errorf("failed to create Docker client: %w", err))
	}

	// Check if must_run changed from false to true (container was stopped, now should be running)
	if d.HasChange("must_run") {
		old, new := d.GetChange("must_run")
		if !old.(bool) && new.(bool) {
			// must_run changed from false to true - need to start the container
			log.Printf("[INFO] must_run changed from false to true, starting container %s", d.Id())

			// Check if start is enabled
			if d.Get("start").(bool) {
				options := container.StartOptions{}
				if err := client.ContainerStart(ctx, d.Id(), options); err != nil {
					return diag.Errorf("Unable to start container: %s", err)
				}
				log.Printf("[INFO] Successfully started container %s", d.Id())
			}
		}
	}

	// Handle other attribute updates
	attrs := []string{
		"restart", "max_retry_count", "cpu_shares", "memory", "memory_reservation", "cpu_set", "memory_swap",
		"device_read_bps", "device_read_iops", "device_write_bps", "device_write_iops",
	}
	for _, attr := range attrs {
		if d.HasChange(attr) {

			// TODO update ulimits
			// Updating ulimits seems not to work well.
			// It succeeds to run `DockerClient.ContainerUpdate` with `ulimit` but actually `ulimit` aren't changed.
			// https://github.com/terraform-providers/terraform-provider-docker/pull/236#discussion_r373819536
			// ulimits := []*units.Ulimit{}
			// if v, ok := d.GetOk("ulimit"); ok {
			// 	ulimits = ulimitsToDockerUlimits(v.(*schema.Set))
			// }

			resources := container.Resources{
				CPUShares:         int64(d.Get("cpu_shares").(int)),
				Memory:            int64(d.Get("memory").(int)) * 1024 * 1024,
				MemoryReservation: int64(d.Get("memory_reservation").(int)) * 1024 * 1024,
				CpusetCpus:        d.Get("cpu_set").(string),
				// Ulimits:    ulimits,
			}
			if v, ok := d.GetOk("device_read_bps"); ok {
				resources.BlkioDeviceReadBps = throttleDeviceSetToDockerThrottleDevices(v.(*schema.Set))
			}
			if v, ok := d.GetOk("device_read_iops"); ok {
				resources.BlkioDeviceReadIOps = throttleDeviceSetToDockerThrottleDevices(v.(*schema.Set))
			}
			if v, ok := d.GetOk("device_write_bps"); ok {
				resources.BlkioDeviceWriteBps = throttleDeviceSetToDockerThrottleDevices(v.(*schema.Set))
			}
			if v, ok := d.GetOk("device_write_iops"); ok {
				resources.BlkioDeviceWriteIOps = throttleDeviceSetToDockerThrottleDevices(v.(*schema.Set))
			}

			updateConfig := container.UpdateConfig{
				RestartPolicy: container.RestartPolicy{
					Name:              container.RestartPolicyMode(d.Get("restart").(string)),
					MaximumRetryCount: d.Get("max_retry_count").(int),
				},
				Resources: resources,
			}

			if ms, ok := d.GetOk("memory_swap"); ok {
				a := int64(ms.(int))
				if a > 0 {
					a = a * 1024 * 1024
				}
				// QF1008: could remove embedded field "Resources" from selector
				updateConfig.Resources.MemorySwap = a //nolint:staticcheck
			}
			_, err = client.ContainerUpdate(ctx, d.Id(), updateConfig)
			if err != nil {
				return diag.Errorf("Unable to update a container: %v", err)
			}
			break
		}
	}

	return nil
}

func resourceDockerContainerDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	client, err := meta.(*ProviderConfig).MakeClient(ctx, d)
	if err != nil {
		return diag.FromErr(fmt.Errorf("failed to create Docker client: %w", err))
	}

	if !d.Get("attach").(bool) {
		// Stop the container before removing if destroy_grace_seconds is defined
		var timeout int
		if d.Get("destroy_grace_seconds").(int) > 0 {
			timeout = d.Get("destroy_grace_seconds").(int)
		}

		log.Printf("[INFO] Stopping Container '%s' with timeout %v", d.Id(), timeout)
		if err := client.ContainerStop(ctx, d.Id(), *&container.StopOptions{Timeout: &timeout}); err != nil { //nolint
			if !containsIgnorableErrorMessage(err.Error(), "No such container") {
				return diag.Errorf("Error stopping container %s: %s", d.Id(), err)
			}
		}
	}

	removeOpts := container.RemoveOptions{
		RemoveVolumes: d.Get("remove_volumes").(bool),
		Force:         true,
	}

	log.Printf("[INFO] Removing Container '%s'", d.Id())
	if err := client.ContainerRemove(ctx, d.Id(), removeOpts); err != nil {
		if !containsIgnorableErrorMessage(err.Error(), "No such container", "is already in progress") {
			return diag.Errorf("Error deleting container %s: %s", d.Id(), err)
		}
	}

	waitCondition := container.WaitConditionNotRunning
	if d.Get("rm").(bool) {
		waitCondition = container.WaitConditionRemoved
	}

	log.Printf("[INFO] Waiting for Container '%s' with condition '%s'", d.Id(), waitCondition)
	waitOkC, errorC := client.ContainerWait(ctx, d.Id(), waitCondition)
	select {
	case waitOk := <-waitOkC:
		log.Printf("[INFO] Container exited with code [%v]: '%s'", waitOk.StatusCode, d.Id())
	case err := <-errorC:
		if !containsIgnorableErrorMessage(err.Error(), "No such container", "is already in progress") {
			return diag.Errorf("Error waiting for container removal '%s': %s", d.Id(), err)
		}
		log.Printf("[INFO] Waiting for Container '%s' error: '%s'", d.Id(), err.Error())
	}

	d.SetId("")
	return nil
}

func fetchDockerContainer(ctx context.Context, ID string, client *client.Client) (*container.Summary, error) {
	apiContainers, err := client.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		// ST1005: error strings should not end with punctuation or newlines
		return nil, fmt.Errorf("error fetching container information from Docker: %s\n", err) //nolint:staticcheck
	}

	for _, apiContainer := range apiContainers {
		if apiContainer.ID == ID {
			return &apiContainer, nil
		}
	}

	return nil, nil
}
