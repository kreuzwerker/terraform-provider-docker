package provider

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func TestMapTypeMapValsToStringSlice(t *testing.T) {
	typeMap := make(map[string]interface{})
	typeMap["foo"] = "bar"
	typeMap[""] = ""
	stringSlice := mapTypeMapValsToStringSlice(typeMap)
	if len(stringSlice) != 1 {
		t.Fatalf("slice should have length 1 but has %v", len(stringSlice))
	}
}

func TestAccDockerContainer_private_image(t *testing.T) {
	registry := "127.0.0.1:15000"
	image := "127.0.0.1:15000/tftest-service:v1"
	wd, _ := os.Getwd()
	dockerConfig := strings.ReplaceAll(filepath.Join(wd, "..", "..", "scripts", "testing", "dockerconfig.json"), "\\", "\\\\")
	ctx := context.Background()

	var c container.InspectResponse
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerPrivateImage"), registry, dockerConfig, image),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
				),
			},
		},
		CheckDestroy: func(state *terraform.State) error {
			return checkAndRemoveImages(ctx, state)
		},
	})
}

func TestAccDockerContainer_basic(t *testing.T) {
	resourceName := "docker_container.foo"
	var c container.InspectResponse

	updateConfig := loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerUpdateConfig")
	if testAccRunsOnRootlessPodman(t) {
		// rootless Podman cannot pin a container to CPUs: the cpuset cgroup controller is not delegated to users
		updateConfig = strings.ReplaceAll(updateConfig, `cpu_set         = "0-1"`, "")
	}
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning(resourceName, &c),
				),
			},
			{
				// Docker and Podman 5 update the container in place, older versions of Podman replace it
				Config: updateConfig,
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning(resourceName, &c),
					resource.TestCheckResourceAttr(resourceName, "restart", "on-failure"),
					resource.TestCheckResourceAttr(resourceName, "max_retry_count", "5"),
					resource.TestCheckResourceAttr(resourceName, "cpu_shares", "32"),
					resource.TestCheckResourceAttr(resourceName, "memory", "512"),
					resource.TestCheckResourceAttr(resourceName, "memory_swap", "2048"),
				),
			},
			{
				Config:   updateConfig,
				PlanOnly: true,
			},
			{
				ResourceName:      "docker_container.foo",
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{
					"attach",
					"log_driver",
					"logs",
					"must_run",
					"restart",
					"rm",
					"start",
					"wait",
					"wait_timeout",
					"container_logs",
					"destroy_grace_seconds",
					"upload",
					"remove_volumes",
					"init",

					// TODO mavogel: Will be done in #74 (import resources)
					"volumes",
					"network_advanced",
					"container_read_refresh_timeout_milliseconds",
				},
			},
		},
	})
}

func TestAccDockerContainer_init(t *testing.T) {
	resourceName := "docker_container.fooinit"
	var c container.InspectResponse
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerInitConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning(resourceName, &c),
				),
			},
			{
				ResourceName:      "docker_container.fooinit",
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{
					"attach",
					"log_driver",
					"logs",
					"must_run",
					"restart",
					"rm",
					"start",
					"wait",
					"wait_timeout",
					"container_logs",
					"destroy_grace_seconds",
					"upload",
					"remove_volumes",

					// TODO mavogel: Will be done in #74 (import resources)
					"volumes",
					"network_advanced",
					"container_read_refresh_timeout_milliseconds",
				},
			},
		},
	})
}

func TestAccDockerContainer_basic_network(t *testing.T) {
	var c container.InspectResponse
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerWith2BridgeNetworkConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					resource.TestCheckResourceAttr("docker_container.foo", "bridge", ""),
					resource.TestCheckResourceAttr("docker_container.foo", "network_data.#", "2"),
					resource.TestCheckResourceAttrSet("docker_container.foo", "network_data.0.network_name"),
					resource.TestCheckResourceAttrSet("docker_container.foo", "network_data.0.ip_address"),
					resource.TestCheckResourceAttrSet("docker_container.foo", "network_data.0.ip_prefix_length"),
					resource.TestCheckResourceAttrSet("docker_container.foo", "network_data.0.gateway"),
					resource.TestCheckResourceAttrSet("docker_container.foo", "network_data.1.network_name"),
					resource.TestCheckResourceAttrSet("docker_container.foo", "network_data.1.ip_address"),
					resource.TestCheckResourceAttrSet("docker_container.foo", "network_data.1.ip_prefix_length"),
					resource.TestCheckResourceAttrSet("docker_container.foo", "network_data.1.gateway"),
				),
			},
		},
	})
}

func TestAccDockerContainer_2networks_withmode(t *testing.T) {
	var c container.InspectResponse
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainer2NetworksConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					resource.TestCheckResourceAttr("docker_container.foo", "bridge", ""),
					resource.TestCheckResourceAttr("docker_container.foo", "network_data.#", "2"),
					resource.TestCheckResourceAttrSet("docker_container.foo", "network_data.0.network_name"),
					resource.TestCheckResourceAttrSet("docker_container.foo", "network_data.0.ip_address"),
					resource.TestCheckResourceAttrSet("docker_container.foo", "network_data.0.ip_prefix_length"),
					resource.TestCheckResourceAttrSet("docker_container.foo", "network_data.0.gateway"),
					resource.TestCheckResourceAttrSet("docker_container.foo", "network_data.1.network_name"),
					resource.TestCheckResourceAttrSet("docker_container.foo", "network_data.1.ip_address"),
					resource.TestCheckResourceAttrSet("docker_container.foo", "network_data.1.ip_prefix_length"),
					resource.TestCheckResourceAttrSet("docker_container.foo", "network_data.1.gateway"),
					resource.TestCheckResourceAttr("docker_container.bar", "bridge", ""),
					resource.TestCheckResourceAttr("docker_container.bar", "network_data.#", "1"),
					resource.TestCheckResourceAttrSet("docker_container.bar", "network_data.0.network_name"),
					resource.TestCheckResourceAttrSet("docker_container.bar", "network_data.0.ip_address"),
					resource.TestCheckResourceAttrSet("docker_container.bar", "network_data.0.ip_prefix_length"),
					resource.TestCheckResourceAttrSet("docker_container.bar", "network_data.0.gateway"),
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainer2NetworksConfig"),
				PlanOnly: true,
			},
		},
	})
}

func TestAccDockerContainer_volume(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		if len(c.Mounts) != 1 {
			return fmt.Errorf("Incorrect number of mounts: expected 1, got %d", len(c.Mounts))
		}

		for _, v := range c.Mounts {
			if v.Name != "testAccDockerContainerVolume_volume" {
				continue
			}

			if v.Destination != "/tmp/volume" {
				return fmt.Errorf("Bad destination on mount: expected /tmp/volume, got %q", v.Destination)
			}

			// Podman does not report the mode of a mount
			if testAccIsPodman(t) {
				if !v.RW {
					return fmt.Errorf("Bad mode on mount: expected a writable mount")
				}
			} else if v.Mode != "rw" {
				return fmt.Errorf("Bad mode on mount: expected rw, got %q", v.Mode)
			}

			return nil
		}

		return fmt.Errorf("Mount for testAccDockerContainerVolume_volume not found")
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerVolumeConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerVolumeConfig"),
				PlanOnly: true,
			},
		},
	})
}

func TestAccDockerContainer_mounts(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		expectedMounts := 2
		if testAccIsPodman(t) {
			// Podman does not list tmpfs mounts as mounts, only in the host config
			expectedMounts = 1
			if _, ok := c.HostConfig.Tmpfs["/mount/tmpfs"]; !ok {
				return fmt.Errorf("tmpfs mount /mount/tmpfs not found: %v", c.HostConfig.Tmpfs)
			}
		}
		if len(c.Mounts) != expectedMounts {
			return fmt.Errorf("Incorrect number of mounts: expected %d, got %d", expectedMounts, len(c.Mounts))
		}

		for _, v := range c.Mounts {
			if v.Destination != "/mount/test" && v.Destination != "/mount/tmpfs" {
				return fmt.Errorf("Bad destination on mount: expected /mount/test or /mount/tmpfs, got %q", v.Destination)
			}
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerMountsConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo_mounts", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo_mounts", "mounts.#", "2"),
					resource.TestCheckNoResourceAttr("docker_container.foo_mounts", "tmpfs.%"),
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerMountsConfig"),
				PlanOnly: true,
			},
		},
	})
}

func TestAccDockerContainer_tmpfs(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		if len(c.HostConfig.Tmpfs) != 1 {
			return fmt.Errorf("Incorrect number of tmpfs: expected 1, got %d", len(c.HostConfig.Tmpfs))
		}

		for mountPath := range c.HostConfig.Tmpfs {
			if mountPath != "/mount/tmpfs" {
				return fmt.Errorf("Bad destination on tmpfs: expected /mount/tmpfs, got %q", mountPath)
			}
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerTmpfsConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "tmpfs./mount/tmpfs", "rw,noexec,nosuid"),
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerTmpfsConfig"),
				PlanOnly: true,
			},
		},
	})
}

func TestAccDockerContainer_sysctls(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		// Podman does not report the sysctls of a container, so the kernel parameter is read in the container
		if testAccIsPodman(t) {
			out, err := testAccContainerCLI(t, "exec", c.ID, "cat", "/proc/sys/net/ipv4/ip_forward").Output()
			if err != nil {
				return fmt.Errorf("Unable to read the sysctl net.ipv4.ip_forward in the container: %s", err)
			}
			if value := strings.TrimSpace(string(out)); value != "1" {
				return fmt.Errorf("Bad value for sysctl net.ipv4.ip_forward: expected 1, got %s", value)
			}
			return nil
		}

		if len(c.HostConfig.Sysctls) != 1 {
			return fmt.Errorf("Incorrect number of sysctls: expected 1, got %d", len(c.HostConfig.Sysctls))
		}

		if ctl, ok := c.HostConfig.Sysctls["net.ipv4.ip_forward"]; ok {
			if ctl != "1" {
				return fmt.Errorf("Bad value for sysctl net.ipv4.ip_forward: expected 1, got %s", ctl)
			}
		} else {
			return fmt.Errorf("net.ipv4.ip_forward not found in Sysctls")
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerSysctlsConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "sysctls.net.ipv4.ip_forward", "1"),
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerSysctlsConfig"),
				PlanOnly: true,
			},
		},
	})
}

func TestAccDockerContainer_groupadd_id(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		if len(c.HostConfig.GroupAdd) != 1 || c.HostConfig.GroupAdd[0] != "100" {
			return fmt.Errorf("Wrong group add: %s", c.HostConfig.GroupAdd)
		}
		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerGroupAddIdConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
				),
			},
		},
	})
}

func TestAccDockerContainer_groupadd_name(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		if len(c.HostConfig.GroupAdd) != 1 || c.HostConfig.GroupAdd[0] != "users" {
			return fmt.Errorf("Wrong group add: %s", c.HostConfig.GroupAdd)
		}
		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerGroupAddNameConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
				),
			},
		},
	})
}

func TestAccDockerContainer_groupadd_multiple(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		if len(c.HostConfig.GroupAdd) != 3 {
			return fmt.Errorf("Wrong group add: %s", c.HostConfig.GroupAdd)
		}
		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerGroupAddMultipleConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
				),
			},
		},
	})
}

func TestAccDockerContainer_tty(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		if !c.Config.Tty {
			return fmt.Errorf("Tty not enabled")
		}
		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerTTYConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
				),
			},
		},
	})
}

func TestAccDockerContainer_STDIN_Enabled(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		if !c.Config.OpenStdin {
			return fmt.Errorf("STDIN not enabled")
		}
		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerSTDIN_Config"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
				),
			},
		},
	})
}

func TestAccDockerContainer_customized(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		if len(c.Config.Entrypoint) < 3 ||
			(c.Config.Entrypoint[0] != "/bin/bash" &&
				c.Config.Entrypoint[1] != "-c" &&
				c.Config.Entrypoint[2] != "ping localhost") {
			return fmt.Errorf("Container wrong entrypoint: %s", c.Config.Entrypoint)
		}

		if c.Config.User != "root:root" {
			return fmt.Errorf("Container wrong user: %s", c.Config.User)
		}

		if c.HostConfig.RestartPolicy.Name == "on-failure" {
			if c.HostConfig.RestartPolicy.MaximumRetryCount != 5 {
				return fmt.Errorf("Container has wrong restart policy max retry count: %d", c.HostConfig.RestartPolicy.MaximumRetryCount)
			}
		} else {
			return fmt.Errorf("Container has wrong restart policy: %s", c.HostConfig.RestartPolicy.Name)
		}

		if c.HostConfig.Memory != (512 * 1024 * 1024) {
			return fmt.Errorf("Container has wrong memory setting: %d", c.HostConfig.Memory)
		}
		if c.HostConfig.MemoryReservation != (256 * 1024 * 1024) {
			return fmt.Errorf("Container has wrong memory-reservation setting: %d", c.HostConfig.MemoryReservation)
		}

		if c.HostConfig.MemorySwap != (2048 * 1024 * 1024) {
			return fmt.Errorf("Container has wrong memory swap setting: %d\n\r\tPlease check that you machine supports memory swap (you can do that by running 'docker info' command).", c.HostConfig.MemorySwap)
		}

		if c.HostConfig.ShmSize != (128 * 1024 * 1024) {
			return fmt.Errorf("Container has wrong shared memory setting: %d", c.HostConfig.ShmSize)
		}

		if c.HostConfig.CPUShares != 32 {
			return fmt.Errorf("Container has wrong cpu shares setting: %d", c.HostConfig.CPUShares)
		}

		if c.HostConfig.CpusetCpus != "0-1" {
			return fmt.Errorf("Container has wrong cpu set setting: %s", c.HostConfig.CpusetCpus)
		}

		if len(c.HostConfig.DNS) != 1 {
			return fmt.Errorf("Container does not have the correct number of dns entries: %d", len(c.HostConfig.DNS))
		}

		if c.HostConfig.DNS[0] != "8.8.8.8" {
			return fmt.Errorf("Container has wrong dns setting: %v", c.HostConfig.DNS[0])
		}

		if len(c.HostConfig.DNSOptions) != 1 {
			return fmt.Errorf("Container does not have the correct number of dns option entries: %d", len(c.HostConfig.DNS))
		}

		if c.HostConfig.DNSOptions[0] != "rotate" {
			return fmt.Errorf("Container has wrong dns option setting: %v", c.HostConfig.DNS[0])
		}

		if len(c.HostConfig.DNSSearch) != 1 {
			return fmt.Errorf("Container does not have the correct number of dns search entries: %d", len(c.HostConfig.DNS))
		}

		if c.HostConfig.DNSSearch[0] != "example.com" {
			return fmt.Errorf("Container has wrong dns search setting: %v", c.HostConfig.DNS[0])
		}

		if len(c.HostConfig.CapAdd) != 1 {
			return fmt.Errorf("Container does not have the correct number of Capabilities in ADD: %d", len(c.HostConfig.CapAdd))
		}

		if c.HostConfig.CapAdd[0] != "ALL" {
			return fmt.Errorf("Container has wrong CapAdd setting: %v", c.HostConfig.CapAdd[0])
		}

		if len(c.HostConfig.CapDrop) != 1 {
			return fmt.Errorf("Container does not have the correct number of Capabilities in Drop: %d", len(c.HostConfig.CapDrop))
		}

		if c.HostConfig.CapDrop[0] != "CAP_SYS_ADMIN" {
			return fmt.Errorf("Container has wrong CapDrop setting: %v", c.HostConfig.CapDrop[0])
		}

		if c.HostConfig.CPUShares != 32 {
			return fmt.Errorf("Container has wrong cpu shares setting: %d", c.HostConfig.CPUShares)
		}

		if c.HostConfig.CPUShares != 32 {
			return fmt.Errorf("Container has wrong cpu shares setting: %d", c.HostConfig.CPUShares)
		}

		if c.Config.Labels["env"] != "prod" || c.Config.Labels["role"] != "test" {
			return fmt.Errorf("Container does not have the correct labels")
		}

		if c.HostConfig.LogConfig.Type != "json-file" {
			return fmt.Errorf("Container does not have the correct log config: %s", c.HostConfig.LogConfig.Type)
		}

		if c.HostConfig.LogConfig.Config["max-size"] != "10m" {
			return fmt.Errorf("Container does not have the correct max-size log option: %v", c.HostConfig.LogConfig.Config["max-size"])
		}

		if c.HostConfig.LogConfig.Config["max-file"] != "20" {
			return fmt.Errorf("Container does not have the correct max-file log option: %v", c.HostConfig.LogConfig.Config["max-file"])
		}

		if len(c.HostConfig.ExtraHosts) != 2 {
			return fmt.Errorf("Container does not have correct number of extra host entries, got %d", len(c.HostConfig.ExtraHosts))
		}

		if c.HostConfig.ExtraHosts[0] != "testhost:10.0.1.0" {
			return fmt.Errorf("Container has incorrect extra host string at 0: %q", c.HostConfig.ExtraHosts[0])
		}

		if c.HostConfig.ExtraHosts[1] != "testhost2:10.0.2.0" {
			return fmt.Errorf("Container has incorrect extra host string at 1: %q", c.HostConfig.ExtraHosts[1])
		}

		if _, ok := c.NetworkSettings.Networks["test"]; !ok {
			return fmt.Errorf("Container is not connected to the right user defined network: test")
		}

		if len(c.HostConfig.Ulimits) != 2 {
			return fmt.Errorf("Container doesn't have 2 ulimits")
		}

		if c.HostConfig.Ulimits[1].Name != "nproc" {
			return fmt.Errorf("Container doesn't have a nproc ulimit")
		}

		if c.HostConfig.Ulimits[1].Hard != 1024 {
			return fmt.Errorf("Container doesn't have a correct nproc hard limit")
		}

		if c.HostConfig.Ulimits[1].Soft != 512 {
			return fmt.Errorf("Container doesn't have a correct mem nproc limit")
		}

		if c.HostConfig.Ulimits[0].Name != "nofile" {
			return fmt.Errorf("Container doesn't have a nofile ulimit")
		}

		if c.HostConfig.Ulimits[0].Hard != 262144 {
			return fmt.Errorf("Container doesn't have a correct nofile hard limit")
		}

		if c.HostConfig.Ulimits[0].Soft != 200000 {
			return fmt.Errorf("Container doesn't have a correct nofile soft limit")
		}

		if c.HostConfig.PidMode != "host" {
			return fmt.Errorf("Container doesn't have a correct pid mode")
		}
		if c.HostConfig.UsernsMode != "testuser:231072:65536" {
			return fmt.Errorf("Container doesn't have a correct userns mode")
		}
		if c.Config.WorkingDir != "/tmp" {
			return fmt.Errorf("Container doesn't have a correct working dir")
		}

		if c.HostConfig.IpcMode != "private" {
			return fmt.Errorf("Container doesn't have a correct ipc mode")
		}

		if c.Platform != "linux" {
			return fmt.Errorf("Container doesn't have a correct platform")
		}

		// Disabled for tests due to
		// --storage-opt is supported only for overlay over xfs with 'pquota' mount option
		// see https://github.com/kreuzwerker/terraform-provider-docker/issues/177
		// if c.HostConfig.StorageOpt["size"] != "100Mi" {
		// 	return fmt.Errorf("Container does not have the correct size storage option: %v", c.HostConfig.StorageOpt["size"])
		// }

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			skipIfPodman(t, podmanCustomizedContainerReason)
			testAccCheckSwapLimit(t)
		},
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerCustomizedConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					testCheckLabelMap("docker_container.foo", "labels", map[string]string{"env": "prod", "role": "test", "maintainer": "NGINX Docker Maintainers <docker-maint@nginx.com>"}),
				),
			},
		},
	})
}

// podmanCustomizedContainerReason is the reason to skip TestAccDockerContainer_customized on Podman.
// TestAccDockerContainer_noDriftRuntime covers the same attributes on both engines.
const podmanCustomizedContainerReason = "the test uses settings only Docker accepts, e.g. the user namespace mode 'testuser:231072:65536' " +
	"('unrecognized namespace mode' on Podman), and compares the raw response of the engine, which Podman spells differently"

func testAccCheckSwapLimit(t *testing.T) {
	ctx := context.Background()
	client, err := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
	if err != nil {
		t.Fatalf("failed to create Docker client: %v", err)
	}
	info, err := client.Info(ctx)
	if err != nil {
		t.Fatalf("Failed to check swap limit capability: %s", err)
	}

	if !info.SwapLimit {
		t.Skip("Swap limit capability not available, skipping test")
	}
}

func TestAccDockerContainer_uploadPermission(t *testing.T) {
	var c container.InspectResponse
	ctx := context.Background()

	testCheck := func(expectedMode string, checkRootOwnership bool) func(*terraform.State) error {
		return func(*terraform.State) error {
			client, err := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
			if err != nil {
				return fmt.Errorf("failed to create Docker client: %w", err)
			}

			srcPath := "/terraform/test.txt"
			r, _, err := client.CopyFromContainer(ctx, c.ID, srcPath)
			if err != nil {
				return fmt.Errorf("Unable to download a file from container: %s", err)
			}

			tr := tar.NewReader(r)
			if header, err := tr.Next(); err != nil {
				return fmt.Errorf("Unable to read content of tar archive: %s", err)
			} else {
				mode := strconv.FormatInt(header.Mode, 8)
				if !strings.HasSuffix(mode, expectedMode) {
					return fmt.Errorf("File permissions are incorrect: %s", mode)
				}
				if checkRootOwnership && (header.Uid != 0 || header.Gid != 0) {
					return fmt.Errorf("File ownership is incorrect: %d:%d", header.Uid, header.Gid)
				}
			}

			fbuf := new(bytes.Buffer)
			if _, err := fbuf.ReadFrom(tr); err != nil {
				return err
			}
			content := fbuf.String()

			if content != "foo" {
				return fmt.Errorf("file content is invalid")
			}

			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerUploadConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck("744", false),
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.#", "1"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.content", "foo"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.content_base64", ""),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.executable", "true"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.file", "/terraform/test.txt"),
				),
			},
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerUploadConfigPermissions"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck("600", true),
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.#", "1"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.content", "foo"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.content_base64", ""),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.permissions", "0600"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.owner", "root"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.group", "root"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.file", "/terraform/test.txt"),
				),
			},
		},
	})
}

// TestAccDockerContainer_uploadOwner checks that an uploaded file belongs to the configured owner and group.
func TestAccDockerContainer_uploadOwner(t *testing.T) {
	var c container.InspectResponse
	ctx := context.Background()

	testCheck := func(*terraform.State) error {
		client, err := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
		if err != nil {
			return fmt.Errorf("failed to create Docker client: %w", err)
		}

		// the owner is checked inside the container: Podman does not report it in a downloaded archive
		exec, err := client.ContainerExecCreate(ctx, c.ID, container.ExecOptions{
			Cmd: []string{"sh", "-c", `test "$(stat -c %u:%g /terraform/test.txt)" = 1000:1001`},
		})
		if err != nil {
			return fmt.Errorf("Unable to create a exec instance on container: %s", err)
		}

		// Podman refuses to start an exec instance without an attached stream unless it is detached
		if err := client.ContainerExecStart(ctx, exec.ID, container.ExecStartOptions{Detach: testAccIsPodman(t)}); err != nil {
			return fmt.Errorf("Unable to run exec a instance on container: %s", err)
		}

		// a detached exec instance is still running when the start call returns
		execDeadline := time.Now().Add(30 * time.Second)
		for {
			execInspect, err := client.ContainerExecInspect(ctx, exec.ID)
			if err != nil {
				return fmt.Errorf("Unable to inspect the exec instance on container: %s", err)
			}
			if !execInspect.Running {
				if execInspect.ExitCode != 0 {
					return fmt.Errorf("File ownership is incorrect: expected 1000:1001")
				}
				return nil
			}
			if time.Now().After(execDeadline) {
				return fmt.Errorf("exec instance on container is still running after 30 seconds")
			}
			time.Sleep(100 * time.Millisecond)
		}
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerUploadConfigOwner"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "upload.#", "1"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.owner", "1000"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.group", "1001"),
				),
			},
		},
	})
}

func TestAccDockerContainer_uploadSource(t *testing.T) {
	var c container.InspectResponse
	ctx := context.Background()

	wd, _ := os.Getwd()
	testFile := strings.ReplaceAll(filepath.Join(wd, "..", "..", "scripts", "testing", "testingFile"), "\\", "\\\\")
	testFileContent, _ := os.ReadFile(testFile)

	testCheck := func(*terraform.State) error {
		client, err := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
		if err != nil {
			return fmt.Errorf("failed to create Docker client: %w", err)
		}

		srcPath := "/terraform/test.txt"
		r, _, err := client.CopyFromContainer(ctx, c.ID, srcPath)
		if err != nil {
			return fmt.Errorf("Unable to download a file from container: %s", err)
		}

		tr := tar.NewReader(r)
		if header, err := tr.Next(); err != nil {
			return fmt.Errorf("Unable to read content of tar archive: %s", err)
		} else {
			mode := strconv.FormatInt(header.Mode, 8)
			if !strings.HasSuffix(mode, "744") {
				return fmt.Errorf("File permissions are incorrect: %s", mode)
			}
		}

		fbuf := new(bytes.Buffer)
		if _, err := fbuf.ReadFrom(tr); err != nil {
			return err
		}
		content := fbuf.String()
		if content != string(testFileContent) {
			return fmt.Errorf("file content is invalid")
		}

		// we directly exec the container and print the creation timestamp
		// which is easier to use the native docker sdk, by creating, running and attaching a reader to the command.
		execResponse, err := testAccContainerCLI(t, "exec", "-t", "tf-test", "find", "/terraform", "-maxdepth", "1", "-name", "test.txt", "-printf", "%CY-%Cm-%Cd").Output()
		if err != nil {
			return fmt.Errorf("Unable to exec command: %s", err)
		}

		fileCreationTime, err := time.Parse("2006-01-02", string(execResponse))
		if err != nil {
			return fmt.Errorf("Unable to parse file creation time into format: %s", err)
		}

		if fileCreationTime.IsZero() {
			return fmt.Errorf("file creation time is zero: %s", err)
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerUploadSourceConfig"), testFile),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.#", "1"),
					// TODO mavogel: should be content of the source be written to this attribute?
					// resource.TestCheckResourceAttr("docker_container.foo", "upload.0.content", "foo"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.content_base64", ""),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.executable", "true"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.file", "/terraform/test.txt"),
				),
			},
		},
	})
}

func TestAccDockerContainer_uploadSourceHash(t *testing.T) {
	var c container.InspectResponse
	var firstRunId string

	wd, _ := os.Getwd()
	testFile := strings.ReplaceAll(filepath.Join(wd, "..", "..", "scripts", "testing", "testingFile"), "\\", "\\\\")
	hash, _ := os.ReadFile(testFile + ".base64")
	grabFirstCheck := func(*terraform.State) error {
		firstRunId = c.ID
		return nil
	}
	testCheck := func(*terraform.State) error {
		if c.ID == firstRunId {
			return fmt.Errorf("Container should have been recreated due to changed hash")
		}
		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerUploadSourceHashConfig"), testFile, string(hash)),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					grabFirstCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.#", "1"),
				),
			},
			{
				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerUploadSourceHashConfig"), testFile, string(hash)+"arbitrary"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.#", "1"),
				),
			},
		},
	})
}

func TestAccDockerContainer_uploadAsBase64(t *testing.T) {
	var c container.InspectResponse
	ctx := context.Background()

	testCheck := func(srcPath, wantedContent, filePerm string) func(*terraform.State) error {
		return func(*terraform.State) error {
			client, err := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
			if err != nil {
				return fmt.Errorf("failed to create Docker client: %w", err)
			}

			r, _, err := client.CopyFromContainer(ctx, c.ID, srcPath)
			if err != nil {
				return fmt.Errorf("Unable to download a file from container: %s", err)
			}

			tr := tar.NewReader(r)
			if header, err := tr.Next(); err != nil {
				return fmt.Errorf("Unable to read content of tar archive: %s", err)
			} else {
				mode := strconv.FormatInt(header.Mode, 8)
				if !strings.HasSuffix(mode, filePerm) {
					return fmt.Errorf("File permissions are incorrect: %s; wanted: %s", mode, filePerm)
				}
			}

			fbuf := new(bytes.Buffer)
			if _, err := fbuf.ReadFrom(tr); err != nil {
				return err
			}
			gotContent := fbuf.String()

			if wantedContent != gotContent {
				return fmt.Errorf("file content is invalid: want: %q, got: %q", wantedContent, gotContent)
			}

			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerUploadBase64Config"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					// DevSkim: ignore DS173237
					testCheck("/terraform/test1.txt", "894fc3f56edf2d3a4c5fb5cb71df910f958a2ed8", "744"),
					testCheck("/terraform/test2.txt", "foobar", "644"),
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.#", "2"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.content", ""),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.content_base64", "ODk0ZmMzZjU2ZWRmMmQzYTRjNWZiNWNiNzFkZjkxMGY5NThhMmVkOA=="),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.executable", "true"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.file", "/terraform/test1.txt"),
					// TODO mavogel: should be content of the source be written to this attribute?
					// resource.TestCheckResourceAttr("docker_container.foo", "upload.1.content", "foo"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.1.content_base64", ""),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.1.executable", "false"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.1.file", "/terraform/test2.txt"),
				),
			},
			// We add a second on purpose to detect if there is a dirty plan
			// although the file content did not change
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerUploadBase64Config"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					// DevSkim: ignore DS173237
					testCheck("/terraform/test1.txt", "894fc3f56edf2d3a4c5fb5cb71df910f958a2ed8", "744"),
					testCheck("/terraform/test2.txt", "foobar", "644"),
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.#", "2"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.content", ""),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.content_base64", "ODk0ZmMzZjU2ZWRmMmQzYTRjNWZiNWNiNzFkZjkxMGY5NThhMmVkOA=="),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.executable", "true"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.0.file", "/terraform/test1.txt"),
					// TODO mavogel: should be content of the source be written to this attribute?
					// resource.TestCheckResourceAttr("docker_container.foo", "upload.1.content", "foo"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.1.content_base64", ""),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.1.executable", "false"),
					resource.TestCheckResourceAttr("docker_container.foo", "upload.1.file", "/terraform/test2.txt"),
				),
			},
		},
	})
}

func TestAccDockerContainer_multipleUploadContentsConfig(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: `
				resource "docker_image" "foo" {
					name         = "nginx:latest"
					keep_locally = true
				}

				resource "docker_container" "foo" {
					name     = "tf-test"
					image    = docker_image.foo.image_id
					must_run = "false"

					upload {
						content        = "foobar"
						content_base64 = base64encode("barbaz")
						file           = "/terraform/test1.txt"
						executable     = true
					}
				}
				`,
				ExpectError: regexp.MustCompile(`.*only one of 'content', 'content_base64', or 'source' can be set.*`),
			},
		},
	})
}

func TestAccDockerContainer_noUploadContentsConfig(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: `
				resource "docker_image" "foo" {
					name         = "nginx:latest"
					keep_locally = true
				}

				resource "docker_container" "foo" {
					name     = "tf-test"
					image    = docker_image.foo.image_id
					must_run = "false"

					upload {
						file           = "/terraform/test1.txt"
						executable     = true
					}
				}
				`,
				ExpectError: regexp.MustCompile(`.* one of 'content', 'content_base64', or 'source' must be set.*`),
			},
		},
	})
}

func TestAccDockerContainer_device(t *testing.T) {
	var c container.InspectResponse
	ctx := context.Background()

	testCheck := func(*terraform.State) error {
		client, err := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
		if err != nil {
			return fmt.Errorf("failed to create Docker client: %w", err)
		}

		createExecOpts := container.ExecOptions{
			Cmd: []string{"dd", "if=/dev/zero_test", "of=/tmp/test.txt", "count=10", "bs=1"},
		}

		exec, err := client.ContainerExecCreate(ctx, c.ID, createExecOpts)
		if err != nil {
			return fmt.Errorf("Unable to create a exec instance on container: %s", err)
		}

		// Podman refuses to start an exec instance without an attached stream unless it is detached
		startExecOpts := container.ExecStartOptions{Detach: testAccIsPodman(t)}
		if err := client.ContainerExecStart(ctx, exec.ID, startExecOpts); err != nil {
			return fmt.Errorf("Unable to run exec a instance on container: %s", err)
		}

		// a detached exec instance is still running when the start call returns
		execDeadline := time.Now().Add(30 * time.Second)
		for {
			execInspect, err := client.ContainerExecInspect(ctx, exec.ID)
			if err != nil {
				return fmt.Errorf("Unable to inspect the exec instance on container: %s", err)
			}
			if !execInspect.Running {
				break
			}
			if time.Now().After(execDeadline) {
				return fmt.Errorf("exec instance on container is still running after 30 seconds")
			}
			time.Sleep(100 * time.Millisecond)
		}

		srcPath := "/tmp/test.txt"
		out, _, err := client.CopyFromContainer(ctx, c.ID, srcPath)
		if err != nil {
			return fmt.Errorf("Unable to download a file from container: %s", err)
		}

		tr := tar.NewReader(out)
		if _, err := tr.Next(); err != nil {
			return fmt.Errorf("Unable to read content of tar archive: %s", err)
		}

		fbuf := new(bytes.Buffer)
		if _, err := fbuf.ReadFrom(tr); err != nil {
			return err
		}
		content := fbuf.Bytes()

		if len(content) != 10 {
			return fmt.Errorf("Incorrect size of file: %d", len(content))
		}
		for _, value := range content {
			if value != 0 {
				return fmt.Errorf("Incorrect content in file: %v", content)
			}
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerDeviceConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "devices.#", "2"),
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerDeviceConfig"),
				PlanOnly: true,
			},
		},
	})
}

// TestAccDockerContainer_hostIPv6 checks that an extra host with an IPv6 address does not cause a diff.
func TestAccDockerContainer_hostIPv6(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		extraHosts := strings.Join(c.HostConfig.ExtraHosts, " ")
		if !strings.Contains(extraHosts, "testhost6:fd00::7") || !strings.Contains(extraHosts, "testhost:10.0.1.0") {
			return fmt.Errorf("Container doesn't have the correct extra hosts: %q", c.HostConfig.ExtraHosts)
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerHostIPv6Config"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "host.#", "2"),
					resource.TestCheckTypeSetElemNestedAttrs("docker_container.foo", "host.*", map[string]string{"host": "testhost6", "ip": "fd00::7"}),
				),
			},
		},
	})
}

func TestAccDockerContainer_port_internal(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		// QF1008: could remove embedded field "NetworkSettingsBase" from selector
		portMap := c.NetworkSettings.NetworkSettingsBase.Ports //nolint:staticcheck
		portBindings, ok := portMap["80/tcp"]
		if !ok || len(portMap["80/tcp"]) == 0 {
			return fmt.Errorf("Port 80 on tcp is not set")
		}

		portBindingsLength := len(portBindings)
		if portBindingsLength != 1 {
			return fmt.Errorf("Expected 1 binding on port 80, but was %d", portBindingsLength)
		}

		if len(portBindings[0].HostIP) == 0 {
			return fmt.Errorf("Expected host IP to be set, but was empty")
		}

		if len(portBindings[0].HostPort) == 0 {
			return fmt.Errorf("Expected host port to be set, but was empty")
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerInternalPortConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.#", "1"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.0.internal", "80"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.0.ip", "0.0.0.0"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.0.protocol", "tcp"),
					testValueHigherEqualThan("docker_container.foo", "ports.0.external", 32768),
				),
			},
		},
	})
}

func TestAccDockerContainer_port_multiple_internal(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		// QF1008: could remove embedded field "NetworkSettingsBase" from selector
		portMap := c.NetworkSettings.NetworkSettingsBase.Ports //nolint:staticcheck
		portBindings, ok := portMap["80/tcp"]
		if !ok || len(portMap["80/tcp"]) == 0 {
			return fmt.Errorf("Port 80 on tcp is not set")
		}

		portBindingsLength := len(portBindings)
		if portBindingsLength != 1 {
			return fmt.Errorf("Expected 1 binding on port 80, but was %d", portBindingsLength)
		}

		if len(portBindings[0].HostIP) == 0 {
			return fmt.Errorf("Expected host IP to be set, but was empty")
		}

		if len(portBindings[0].HostPort) == 0 {
			return fmt.Errorf("Expected host port to be set, but was empty")
		}

		portBindings, ok = portMap["81/tcp"]
		if !ok || len(portMap["81/tcp"]) == 0 {
			return fmt.Errorf("Port 81 on tcp is not set")
		}

		portBindingsLength = len(portBindings)
		if portBindingsLength != 1 {
			return fmt.Errorf("Expected 1 binding on port 81, but was %d", portBindingsLength)
		}

		if len(portBindings[0].HostIP) == 0 {
			return fmt.Errorf("Expected host IP to be set, but was empty")
		}

		if len(portBindings[0].HostPort) == 0 {
			return fmt.Errorf("Expected host port to be set, but was empty")
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerMultipleInternalPortConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.#", "2"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.0.internal", "80"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.0.ip", "0.0.0.0"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.0.protocol", "tcp"),
					testValueHigherEqualThan("docker_container.foo", "ports.0.external", 32768),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.1.internal", "81"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.1.ip", "0.0.0.0"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.1.protocol", "tcp"),
					testValueHigherEqualThan("docker_container.foo", "ports.1.external", 32768),
				),
			},
		},
	})
}

func TestAccDockerContainer_port(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		// QF1008: could remove embedded field "NetworkSettingsBase" from selector
		portMap := c.NetworkSettings.NetworkSettingsBase.Ports //nolint:staticcheck
		portBindings, ok := portMap["80/tcp"]
		if !ok || len(portMap["80/tcp"]) == 0 {
			return fmt.Errorf("Port 80 on tcp is not set")
		}

		portBindingsLength := len(portBindings)
		if portBindingsLength != 1 {
			return fmt.Errorf("Expected 1 binding on port 80, but was %d", portBindingsLength)
		}

		if len(portBindings[0].HostIP) == 0 {
			return fmt.Errorf("Expected host IP to be set, but was empty")
		}

		if len(portBindings[0].HostPort) == 0 {
			return fmt.Errorf("Expected host port to be set, but was empty")
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerPortConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.#", "1"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.0.internal", "80"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.0.ip", "0.0.0.0"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.0.protocol", "tcp"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.0.external", "32787"),
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerPortConfig"),
				PlanOnly: true,
			},
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.#", "0"),
				),
			},
		},
	})
}

// TestAccDockerContainer_publishAllPortsWithPorts checks that the ports which are only published
// because of 'publish_all_ports' do not cause a diff of the configured 'ports'.
func TestAccDockerContainer_publishAllPortsWithPorts(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		// QF1008: could remove embedded field "NetworkSettingsBase" from selector
		portMap := c.NetworkSettings.NetworkSettingsBase.Ports //nolint:staticcheck
		if len(portMap["80/tcp"]) == 0 {
			return fmt.Errorf("Expected the exposed port 80 to be published, but got %v", portMap)
		}
		if len(portMap["8080/tcp"]) != 1 || portMap["8080/tcp"][0].HostPort != "18584" {
			return fmt.Errorf("Expected port 8080 to be published on the host port 18584, but got %v", portMap["8080/tcp"])
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerPublishAllPortsWithPortsConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "publish_all_ports", "true"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.#", "1"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.0.internal", "8080"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.0.external", "18584"),
				),
			},
		},
	})
}

func TestAccDockerContainer_multiple_ports(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		// QF1008: could remove embedded field "NetworkSettingsBase" from selector
		portMap := c.NetworkSettings.NetworkSettingsBase.Ports //nolint:staticcheck
		portBindings, ok := portMap["80/tcp"]
		if !ok || len(portMap["80/tcp"]) == 0 {
			return fmt.Errorf("Port 80 on tcp is not set")
		}

		portBindingsLength := len(portBindings)
		if portBindingsLength != 1 {
			return fmt.Errorf("Expected 1 binding on port 80, but was %d", portBindingsLength)
		}

		if len(portBindings[0].HostIP) == 0 {
			return fmt.Errorf("Expected host IP to be set, but was empty")
		}

		if len(portBindings[0].HostPort) == 0 {
			return fmt.Errorf("Expected host port to be set, but was empty")
		}

		portBindings, ok = portMap["81/tcp"]
		if !ok || len(portMap["81/tcp"]) == 0 {
			return fmt.Errorf("Port 81 on tcp is not set")
		}

		portBindingsLength = len(portBindings)
		if portBindingsLength != 1 {
			return fmt.Errorf("Expected 1 binding on port 81, but was %d", portBindingsLength)
		}

		if len(portBindings[0].HostIP) == 0 {
			return fmt.Errorf("Expected host IP to be set, but was empty")
		}

		if len(portBindings[0].HostPort) == 0 {
			return fmt.Errorf("Expected host port to be set, but was empty")
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerMultiplePortConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.#", "2"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.0.internal", "80"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.0.ip", "0.0.0.0"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.0.protocol", "tcp"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.0.external", "32787"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.1.internal", "81"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.1.ip", "0.0.0.0"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.1.protocol", "tcp"),
					resource.TestCheckResourceAttr("docker_container.foo", "ports.1.external", "32788"),
				),
			},
		},
	})
}

func TestAccDockerContainer_rm(t *testing.T) {
	var c container.InspectResponse
	ctx := context.Background()

	testCheck := func(*terraform.State) error {
		if !c.HostConfig.AutoRemove {
			return fmt.Errorf("Container doesn't have a correct autoremove flag")
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		CheckDestroy:      testAccContainerWaitConditionRemoved(ctx, "docker_container.foo", &c),
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerRmConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttr("docker_container.foo", "rm", "true"),
				),
			},
		},
	})
}

func TestAccDockerContainer_readonly(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		if !c.HostConfig.ReadonlyRootfs {
			return fmt.Errorf("Container isn't readonly")
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerReadOnlyConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttr("docker_container.foo", "read_only", "true"),
				),
			},
		},
	})
}

func TestAccDockerContainer_healthcheck(t *testing.T) {
	var c container.InspectResponse
	testCheck := func(*terraform.State) error {
		if !reflect.DeepEqual(c.Config.Healthcheck.Test, []string{"CMD", "/bin/true"}) {
			return fmt.Errorf("Container doesn't have a correct healthcheck test")
		}
		if c.Config.Healthcheck.Interval != 30000000000 {
			return fmt.Errorf("Container doesn't have a correct healthcheck interval")
		}
		if c.Config.Healthcheck.Timeout != 5000000000 {
			return fmt.Errorf("Container doesn't have a correct healthcheck timeout")
		}
		if c.Config.Healthcheck.StartPeriod != 15000000000 {
			return fmt.Errorf("Container doesn't have a correct healthcheck retries")
		}
		if c.Config.Healthcheck.Retries != 10 {
			return fmt.Errorf("Container doesn't have a correct healthcheck retries")
		}
		return nil
	}
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerHealthcheckConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerHealthcheckConfig"),
				PlanOnly: true,
			},
		},
	})
}

func TestAccDockerContainer_wait(t *testing.T) {
	var c container.InspectResponse
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerWait"),
				ExpectError: regexp.MustCompile(
					`you have supplied a 'wait' argument.*`,
				),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerNotRunning("docker_container.foo", &c),
				),
			},
		},
	})
}

func TestAccDockerContainer_nameattrnochange(t *testing.T) {
	var c container.InspectResponse
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerimageId"), "busybox:1.35.0"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					resource.TestCheckResourceAttr("docker_container.foo", "image", "busybox:1.35.0"),
				),
			},
			{
				Config:   fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerimageId"), "busybox:1.35.0"),
				PlanOnly: true,
			},
		},
	})
}

func TestAccDockerContainer_cpus(t *testing.T) {
	var c container.InspectResponse
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerCpus"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerCpus"),
				PlanOnly: true,
			},
		},
	})
}

func TestAccDockerContainer_nostart(t *testing.T) {
	var c container.InspectResponse
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerNoStartConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerNotRunning("docker_container.foo", &c),
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerNoStartConfig"),
				PlanOnly: true,
			},
		},
	})
}

func TestAccDockerContainer_attach(t *testing.T) {
	var c container.InspectResponse

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerAttachConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerNotRunning("docker_container.foo", &c),
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttr("docker_container.foo", "attach", "true"),
					resource.TestCheckResourceAttr("docker_container.foo", "must_run", "false"),
				),
			},
		},
	})
}

func TestAccDockerContainer_logs(t *testing.T) {
	var c container.InspectResponse

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerLogsConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerNotRunning("docker_container.foo", &c),
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttr("docker_container.foo", "attach", "true"),
					resource.TestCheckResourceAttr("docker_container.foo", "logs", "true"),
					resource.TestCheckResourceAttr("docker_container.foo", "must_run", "false"),
					resource.TestCheckResourceAttr("docker_container.foo", "container_logs", "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n"),
				),
			},
		},
	})
}

func TestAccDockerContainer_exitcode(t *testing.T) {
	var c container.InspectResponse

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerExitCodeConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerWaitConditionNotRunning("docker_container.foo", &c),
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttr("docker_container.foo", "exit_code", "123"),
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerExitCodeConfig"),
				PlanOnly: true,
			},
		},
	})
}

func TestAccDockerContainer_RecreateWhenStopped(t *testing.T) {
	var c container.InspectResponse

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerRecreate"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.redis-container-2", &c),
					resource.TestCheckResourceAttr("docker_container.redis-container-2", "name", "redis-2"),
				),
			},
			{
				PreConfig: func() {
					ctx := context.Background()
					client, _ := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
					err := client.ContainerStop(ctx, "redis-2", container.StopOptions{})
					if err != nil {
						log.Fatalf("During preconfig container stopping: Error stopping container: %s", err)
					}
				},
				Config:             loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerRecreate"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerRecreate"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.redis-container-2", &c),
					resource.TestCheckResourceAttr("docker_container.redis-container-2", "name", "redis-2"),
				),
			},
		},
	})
}

func TestAccDockerContainer_ipv4address(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		networks := c.NetworkSettings.Networks

		if len(networks) != 1 {
			return fmt.Errorf("Container doesn't have a correct network")
		}
		if _, ok := networks["tf-test"]; !ok {
			return fmt.Errorf("Container doesn't have a correct network")
		}
		// Podman does not report the IPAM config of an endpoint, only the resulting address
		if testAccIsPodman(t) {
			if address := c.NetworkSettings.Networks["tf-test"].IPAddress; address != "10.0.1.123" {
				return fmt.Errorf("Container doesn't have a correct IPv4 address: %s", address)
			}
			return nil
		}
		if c.NetworkSettings.Networks["tf-test"].IPAMConfig == nil {
			return fmt.Errorf("Container doesn't have a correct IPAM config")
		}
		if c.NetworkSettings.Networks["tf-test"].IPAMConfig.IPv4Address != "10.0.1.123" {
			return fmt.Errorf("Container doesn't have a correct IPv4 address")
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerNetworksIPv4AddressConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttrSet("docker_container.foo", "network_data.0.mac_address"),
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerNetworksIPv4AddressConfig"),
				PlanOnly: true,
			},
		},
	})
}

func TestAccDockerContainer_ipv6address(t *testing.T) {
	t.Skip("mavogel: need to fix ipv6 network state")
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		networks := c.NetworkSettings.Networks

		if len(networks) != 1 {
			return fmt.Errorf("Container doesn't have a correct network")
		}
		if _, ok := networks["tf-test"]; !ok {
			return fmt.Errorf("Container doesn't have a correct network")
		}
		if c.NetworkSettings.Networks["tf-test"].IPAMConfig == nil {
			return fmt.Errorf("Container doesn't have a correct IPAM config")
		}
		if c.NetworkSettings.Networks["tf-test"].IPAMConfig.IPv6Address != "fd00:0:0:0::123" {
			return fmt.Errorf("Container doesn't have a correct IPv6 address")
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerNetworksIPv6AddressConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
					resource.TestCheckResourceAttr("docker_container.foo", "network_data.0.global_ipv6_address", "fd00:0:0:0::123"),
					resource.TestCheckResourceAttr("docker_container.foo", "network_data.0.global_ipv6_prefix_length", "64"),
					resource.TestCheckResourceAttr("docker_container.foo", "network_data.0.ipv6_gateway", "fd00:0:0:0::f"),
				),
			},
		},
	})
}

func TestAccDockerContainer_dualstackaddress(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		networks := c.NetworkSettings.Networks

		if len(networks) != 1 {
			return fmt.Errorf("Container doesn't have a correct network")
		}
		if _, ok := networks["tf-test"]; !ok {
			return fmt.Errorf("Container doesn't have a correct network")
		}
		// Podman does not report the IPAM config of an endpoint, only the resulting addresses
		if testAccIsPodman(t) {
			endpoint := c.NetworkSettings.Networks["tf-test"]
			if endpoint.IPAddress != "10.0.1.123" {
				return fmt.Errorf("Container doesn't have a correct IPv4 address: %s", endpoint.IPAddress)
			}
			if endpoint.GlobalIPv6Address != "fd00::123" {
				return fmt.Errorf("Container doesn't have a correct IPv6 address: %s", endpoint.GlobalIPv6Address)
			}
			return nil
		}
		if c.NetworkSettings.Networks["tf-test"].IPAMConfig == nil {
			return fmt.Errorf("Container doesn't have a correct IPAM config")
		}
		if c.NetworkSettings.Networks["tf-test"].IPAMConfig.IPv4Address != "10.0.1.123" {
			return fmt.Errorf("Container doesn't have a correct IPv4 address")
		}
		// newer versions of Docker report the address in its compressed form
		if !ipAddressesEqual(c.NetworkSettings.Networks["tf-test"].IPAMConfig.IPv6Address, "fd00:0:0:0::123") {
			return fmt.Errorf("Container doesn't have a correct IPv6 address")
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerNetworksDualStackAddressConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "name", "tf-test"),
				),
			},
			{
				Config:   loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerNetworksDualStackAddressConfig"),
				PlanOnly: true,
			},
		},
	})
}

// TestAccDockerContainer_noDriftRuntime checks that the settings of a container which the
// engines report in their own way do not cause a diff: the image, capabilities, security options,
// log options, stop signal, ulimits, sysctls, resource limits and the like.
func TestAccDockerContainer_noDriftRuntime(t *testing.T) {
	var c container.InspectResponse
	resourceName := "docker_container.foo"

	// the runtimes the engines use by default
	runtime := "runc"
	if testAccRunsOnPodman(t) {
		runtime = "crun"
	}
	config := fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerNoDriftRuntimeConfig"), fmt.Sprintf("runtime = %q", runtime))

	testCheck := func(*terraform.State) error {
		if c.Config.User != "1000:1000" {
			return fmt.Errorf("Container has wrong user: %s", c.Config.User)
		}
		if c.HostConfig.Memory != 256*1024*1024 {
			return fmt.Errorf("Container has wrong memory setting: %d", c.HostConfig.Memory)
		}
		if c.HostConfig.NanoCPUs != 500000000 {
			return fmt.Errorf("Container has wrong cpus setting: %d", c.HostConfig.NanoCPUs)
		}
		if c.HostConfig.Init == nil || !*c.HostConfig.Init {
			return fmt.Errorf("Container has no init process")
		}
		if c.Config.Labels["env"] != "test" {
			return fmt.Errorf("Container does not have the correct labels: %v", c.Config.Labels)
		}
		foundEnv := false
		for _, env := range c.Config.Env {
			if env == "FOO=bar" {
				foundEnv = true
			}
		}
		if !foundEnv {
			return fmt.Errorf("Container does not have the correct environment: %v", c.Config.Env)
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning(resourceName, &c),
					testCheck,
					resource.TestCheckResourceAttr(resourceName, "image", "busybox:1.35.0"),
					resource.TestCheckResourceAttr(resourceName, "hostname", "tftest-host"),
					resource.TestCheckResourceAttr(resourceName, "domainname", "example.org"),
					resource.TestCheckResourceAttr(resourceName, "user", "1000:1000"),
					resource.TestCheckResourceAttr(resourceName, "working_dir", "/tmp"),
					resource.TestCheckResourceAttr(resourceName, "dns.#", "1"),
					resource.TestCheckResourceAttr(resourceName, "dns_opts.#", "1"),
					resource.TestCheckResourceAttr(resourceName, "dns_search.#", "1"),
					resource.TestCheckResourceAttr(resourceName, "capabilities.#", "1"),
					resource.TestCheckTypeSetElemAttr(resourceName, "capabilities.*.add.*", "NET_ADMIN"),
					resource.TestCheckTypeSetElemAttr(resourceName, "capabilities.*.add.*", "CAP_SYS_TIME"),
					resource.TestCheckTypeSetElemAttr(resourceName, "capabilities.*.drop.*", "CAP_CHOWN"),
					resource.TestCheckTypeSetElemAttr(resourceName, "capabilities.*.drop.*", "MKNOD"),
					resource.TestCheckResourceAttr(resourceName, "security_opts.#", "2"),
					resource.TestCheckTypeSetElemAttr(resourceName, "security_opts.*", "no-new-privileges:true"),
					resource.TestCheckTypeSetElemAttr(resourceName, "security_opts.*", "apparmor=unconfined"),
					resource.TestCheckResourceAttr(resourceName, "log_driver", "json-file"),
					resource.TestCheckResourceAttr(resourceName, "log_opts.max-size", "10m"),
					resource.TestCheckResourceAttr(resourceName, "runtime", runtime),
					resource.TestCheckResourceAttr(resourceName, "stop_signal", "SIGQUIT"),
					resource.TestCheckResourceAttr(resourceName, "stop_timeout", "7"),
					resource.TestCheckResourceAttr(resourceName, "init", "true"),
					resource.TestCheckResourceAttr(resourceName, "restart", "on-failure"),
					resource.TestCheckResourceAttr(resourceName, "max_retry_count", "3"),
					resource.TestCheckResourceAttr(resourceName, "shm_size", "128"),
					resource.TestCheckResourceAttr(resourceName, "memory", "256"),
					resource.TestCheckResourceAttr(resourceName, "memory_swap", "512"),
					resource.TestCheckResourceAttr(resourceName, "memory_reservation", "128"),
					resource.TestCheckResourceAttr(resourceName, "cpu_shares", "512"),
					resource.TestCheckResourceAttr(resourceName, "ipc_mode", "private"),
					resource.TestCheckResourceAttr(resourceName, "ulimit.#", "1"),
					resource.TestCheckResourceAttr(resourceName, "sysctls.net.ipv4.ip_unprivileged_port_start", "80"),
					resource.TestCheckResourceAttr(resourceName, "healthcheck.0.interval", "5s"),
					resource.TestCheckResourceAttr(resourceName, "healthcheck.0.retries", "3"),
					resource.TestCheckResourceAttrPair("docker_container.digest", "image", "docker_image.foo", "repo_digest"),
					resource.TestCheckResourceAttr("docker_container.digest", "memory_swap", "-1"),
					resource.TestCheckResourceAttr("docker_container.digest", "stop_signal", "9"),
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
			{
				// the state is read from the engine again
				RefreshState: true,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "image", "busybox:1.35.0"),
					resource.TestCheckResourceAttr(resourceName, "stop_signal", "SIGQUIT"),
					resource.TestCheckResourceAttr(resourceName, "runtime", runtime),
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
		},
	})
}

// TestAccDockerContainer_portsPublishedTwice checks that ports which are not listed in the order
// the engine reports them in, with one container port published twice, do not cause a diff.
func TestAccDockerContainer_portsPublishedTwice(t *testing.T) {
	var c container.InspectResponse

	testCheck := func(*terraform.State) error {
		// QF1008: could remove embedded field "NetworkSettingsBase" from selector
		portMap := c.NetworkSettings.NetworkSettingsBase.Ports //nolint:staticcheck
		if len(portMap["80/tcp"]) != 2 {
			return fmt.Errorf("Expected 2 bindings on port 80, but got %v", portMap["80/tcp"])
		}
		if len(portMap["81/tcp"]) != 1 || portMap["81/tcp"][0].HostPort != "18583" {
			return fmt.Errorf("Expected port 81 to be published on the host port 18583, but got %v", portMap["81/tcp"])
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerPortsPublishedTwiceConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.foo", "ports.#", "3"),
				),
			},
		},
	})
}

// TestAccDockerContainer_noDriftNetwork checks that the network modes, the networks
// and the published ports of a container do not cause a diff.
func TestAccDockerContainer_noDriftNetwork(t *testing.T) {
	var c container.InspectResponse

	// Docker reports the container of the network mode 'container:<name|id>' as it was passed,
	// Podman always reports its ID and the provider resolves the configured name
	sharedContainerAttribute := "id"
	if testAccRunsOnPodman(t) {
		sharedContainerAttribute = "name"
	}
	config := fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerNoDriftNetworkConfig"), sharedContainerAttribute)

	testCheck := func(*terraform.State) error {
		networks := c.NetworkSettings.Networks
		if len(networks) != 2 {
			return fmt.Errorf("Container is not connected to 2 networks: %v", networks)
		}
		endpoint, ok := networks["tftest-nodrift-2"]
		if !ok {
			return fmt.Errorf("Container is not connected to the network tftest-nodrift-2: %v", networks)
		}
		if endpoint.IPAddress != "10.94.2.10" {
			return fmt.Errorf("Container doesn't have a correct IPv4 address: %s", endpoint.IPAddress)
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.mode", &c),
					testCheck,
					resource.TestCheckResourceAttr("docker_container.mode", "network_mode", "tftest-nodrift-1"),
					resource.TestCheckResourceAttr("docker_container.mode", "network_data.#", "2"),
					resource.TestCheckResourceAttr("docker_container.ports", "network_mode", "bridge"),
					resource.TestCheckResourceAttr("docker_container.ports", "network_data.#", "1"),
					resource.TestCheckResourceAttr("docker_container.ports", "network_data.0.network_name", "tftest-nodrift-1"),
					resource.TestCheckResourceAttrSet("docker_container.ports", "network_data.0.ip_address"),
					resource.TestCheckResourceAttrSet("docker_container.ports", "network_data.0.mac_address"),
					resource.TestCheckResourceAttr("docker_container.ports", "ports.#", "3"),
					resource.TestCheckResourceAttr("docker_container.ports", "ports.0.internal", "53"),
					resource.TestCheckResourceAttr("docker_container.ports", "ports.0.external", "15353"),
					resource.TestCheckResourceAttr("docker_container.ports", "ports.0.ip", "127.0.0.1"),
					resource.TestCheckResourceAttr("docker_container.ports", "ports.0.protocol", "udp"),
					resource.TestCheckResourceAttr("docker_container.ports", "ports.1.internal", "80"),
					resource.TestCheckResourceAttr("docker_container.ports", "ports.1.external", "18080"),
					resource.TestCheckResourceAttr("docker_container.ports", "ports.1.ip", "0.0.0.0"),
					resource.TestCheckResourceAttr("docker_container.ports", "ports.2.internal", "8080"),
					testValueHigherEqualThan("docker_container.ports", "ports.2.external", 1024),
					resource.TestCheckResourceAttr("docker_container.default", "network_mode", "bridge"),
					resource.TestCheckResourceAttr("docker_container.default", "publish_all_ports", "true"),
					resource.TestCheckResourceAttr("docker_container.host", "network_mode", "host"),
					resource.TestCheckResourceAttr("docker_container.none", "network_mode", "none"),
					resource.TestCheckResourceAttrWith("docker_container.shared", "network_mode", func(value string) error {
						if !strings.HasPrefix(value, "container:") {
							return fmt.Errorf("expected the network mode of another container, got %s", value)
						}
						return nil
					}),
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
			{
				// the state is read from the engine again
				RefreshState: true,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("docker_container.mode", "network_mode", "tftest-nodrift-1"),
					resource.TestCheckResourceAttr("docker_container.ports", "ports.#", "3"),
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
		},
	})
}

// TestAccDockerContainer_noDriftMounts checks that the mounts, volumes and tmpfs mounts of
// a container do not cause a diff, although the engines report them in different ways.
func TestAccDockerContainer_noDriftMounts(t *testing.T) {
	var c container.InspectResponse
	resourceName := "docker_container.foo"
	// Podman ignores the volume options of a mount, the provider only accepts the ones without effect
	volumeOptions := "no_copy = true"
	if testAccRunsOnPodman(t) {
		volumeOptions = `driver_name = "local"`
	}
	config := fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerNoDriftMountsConfig"), volumeOptions)

	testCheck := func(*terraform.State) error {
		destinations := map[string]container.MountPoint{}
		for _, mountPoint := range c.Mounts {
			destinations[mountPoint.Destination] = mountPoint
		}

		for _, destination := range []string{"/mnt/volume", "/mnt/bind", "/vol/named", "/vol/host", "/vol/anonymous"} {
			if _, ok := destinations[destination]; !ok {
				return fmt.Errorf("Mount %s not found: %v", destination, c.Mounts)
			}
		}
		if destinations["/mnt/volume"].RW || destinations["/mnt/volume"].Name != "tftest-nodrift-volume-1" {
			return fmt.Errorf("Bad mount /mnt/volume: %v", destinations["/mnt/volume"])
		}
		if !destinations["/vol/named"].RW || destinations["/vol/named"].Name != "tftest-nodrift-volume-2" {
			return fmt.Errorf("Bad mount /vol/named: %v", destinations["/vol/named"])
		}
		if destinations["/vol/host"].RW || destinations["/vol/host"].Source != "/tmp" {
			return fmt.Errorf("Bad mount /vol/host: %v", destinations["/vol/host"])
		}
		for _, target := range []string{"/tmpfs/options", "/tmpfs/defaults"} {
			if _, ok := c.HostConfig.Tmpfs[target]; !ok {
				return fmt.Errorf("tmpfs mount %s not found: %v", target, c.HostConfig.Tmpfs)
			}
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning(resourceName, &c),
					testCheck,
					resource.TestCheckResourceAttr(resourceName, "mounts.#", "3"),
					resource.TestCheckResourceAttr(resourceName, "volumes.#", "3"),
					resource.TestCheckResourceAttr(resourceName, "tmpfs.%", "2"),
					resource.TestCheckResourceAttr(resourceName, "tmpfs./tmpfs/options", "rw,noexec,nosuid"),
					resource.TestCheckResourceAttr(resourceName, "tmpfs./tmpfs/defaults", ""),
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
			{
				// the state is read from the engine again
				RefreshState: true,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "mounts.#", "3"),
					resource.TestCheckResourceAttr(resourceName, "tmpfs.%", "2"),
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
		},
	})
}

// TestAccDockerContainer_noDriftHostDirectory checks that a directory of the host which is mounted
// into a container does not cause a diff. On Windows the engine runs in a Linux machine and
// reports the path the directory has there, e.g. '/mnt/c/Users/me/data' for 'C:\Users\me\data'.
func TestAccDockerContainer_noDriftHostDirectory(t *testing.T) {
	var c container.InspectResponse
	resourceName := "docker_container.foo"
	hostDirectory := t.TempDir()
	if err := os.WriteFile(filepath.Join(hostDirectory, "marker"), []byte("from the host"), 0o644); err != nil {
		t.Fatalf("failed to write a file into the host directory: %s", err)
	}
	escapedHostDirectory := strings.ReplaceAll(hostDirectory, "\\", "\\\\")
	config := fmt.Sprintf(loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerNoDriftHostDirectoryConfig"), escapedHostDirectory, escapedHostDirectory)

	testCheck := func(*terraform.State) error {
		destinations := map[string]container.MountPoint{}
		for _, mountPoint := range c.Mounts {
			destinations[mountPoint.Destination] = mountPoint
		}

		for _, destination := range []string{"/mnt/bind", "/vol/host"} {
			mountPoint, ok := destinations[destination]
			if !ok {
				return fmt.Errorf("Mount %s not found: %v", destination, c.Mounts)
			}
			// the last element of the path is the same in the machine of the engine
			if filepath.Base(hostDirectory) != path.Base(mountPoint.Source) {
				return fmt.Errorf("Bad mount %s, expected the directory %s: %v", destination, hostDirectory, mountPoint)
			}
		}
		if !destinations["/mnt/bind"].RW || destinations["/vol/host"].RW {
			return fmt.Errorf("Bad mounts, expected /mnt/bind to be writable and /vol/host to be read-only: %v", c.Mounts)
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning(resourceName, &c),
					testCheck,
					resource.TestCheckResourceAttr(resourceName, "mounts.#", "1"),
					resource.TestCheckTypeSetElemNestedAttrs(resourceName, "mounts.*", map[string]string{"source": hostDirectory}),
					resource.TestCheckTypeSetElemNestedAttrs(resourceName, "volumes.*", map[string]string{"host_path": hostDirectory}),
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
			{
				// the state is read from the engine again
				RefreshState: true,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckTypeSetElemNestedAttrs(resourceName, "mounts.*", map[string]string{"source": hostDirectory}),
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
		},
	})
}

// /////////
// HELPERS
// /////////
func testAccContainerRunning(resourceName string, runningContainer *container.InspectResponse) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		ctx := context.Background()
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return fmt.Errorf("Resource with name '%s' not found in state", resourceName)
		}

		if rs.Primary.ID == "" {
			return fmt.Errorf("No ID is set")
		}

		client, err := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
		if err != nil {
			return fmt.Errorf("failed to create Docker client: %w", err)
		}
		containers, err := client.ContainerList(ctx, container.ListOptions{})
		if err != nil {
			return err
		}

		for _, c := range containers {
			if c.ID == rs.Primary.ID {
				inspected, err := client.ContainerInspect(ctx, c.ID)
				if err != nil {
					return fmt.Errorf("Container could not be inspected: %s", err)
				}
				*runningContainer = inspected
				return nil
			}
		}

		return fmt.Errorf("Container not found: %s", rs.Primary.ID)
	}
}

func testAccContainerNotRunning(n string, runningContainer *container.InspectResponse) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		ctx := context.Background()
		rs, ok := s.RootModule().Resources[n]
		if !ok {
			return fmt.Errorf("Not found: %s", n)
		}

		if rs.Primary.ID == "" {
			return fmt.Errorf("No ID is set")
		}

		client, err := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
		if err != nil {
			return fmt.Errorf("failed to create Docker client: %w", err)
		}
		containers, err := client.ContainerList(ctx, container.ListOptions{
			All: true,
		})
		if err != nil {
			return err
		}

		for _, c := range containers {
			if c.ID == rs.Primary.ID {
				inspected, err := client.ContainerInspect(ctx, c.ID)
				if err != nil {
					return fmt.Errorf("Container could not be inspected: %s", err)
				}
				*runningContainer = inspected

				if runningContainer.State.Running {
					return fmt.Errorf("Container is running: %s", rs.Primary.ID)
				}
			}
		}

		return nil
	}
}

func testAccContainerWaitConditionNotRunning(n string, ct *container.InspectResponse) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		ctx := context.Background()
		rs, ok := s.RootModule().Resources[n]
		if !ok {
			return fmt.Errorf("Not found: %s", n)
		}

		if rs.Primary.ID == "" {
			return fmt.Errorf("No ID is set")
		}

		client, err := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
		if err != nil {
			return fmt.Errorf("failed to create Docker client: %w", err)
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()

		statusC, errC := client.ContainerWait(ctx, rs.Primary.ID, container.WaitConditionNotRunning)

		select {
		case err := <-errC:
			if err != nil {
				return fmt.Errorf("Container is still running")
			}
		case <-statusC:
		}

		return nil
	}
}

func testAccContainerWaitConditionRemoved(ctx context.Context, n string, ct *container.InspectResponse) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[n]
		if !ok {
			return fmt.Errorf("Not found: %s", n)
		}

		if rs.Primary.ID == "" {
			return fmt.Errorf("No ID is set")
		}

		client, err := testAccProvider.Meta().(*ProviderConfig).MakeClient(ctx, nil)
		if err != nil {
			return fmt.Errorf("failed to create Docker client: %w", err)
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()

		statusC, errC := client.ContainerWait(ctx, rs.Primary.ID, container.WaitConditionRemoved)

		select {
		case err := <-errC:
			if err != nil {
				if !containsIgnorableErrorMessage(err.Error(), "No such container", "is already in progress") {
					return fmt.Errorf("Container has not been removed: '%s'", err.Error())
				}
			}
		case <-statusC:
		}

		return nil
	}
}

func testValueHigherEqualThan(name, key string, value int) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		ms := s.RootModule()
		rs, ok := ms.Resources[name]
		if !ok {
			return fmt.Errorf("Not found: %s", name)
		}

		is := rs.Primary
		if is == nil {
			return fmt.Errorf("No primary instance: %s", name)
		}

		vRaw, ok := is.Attributes[key]
		if !ok {
			return fmt.Errorf("%s: Attribute '%s' not found", name, key)
		}

		v, err := strconv.Atoi(vRaw)
		if err != nil {
			return fmt.Errorf("'%s' is not a number", vRaw)
		}

		if v < value {
			return fmt.Errorf("'%v' is smaller than '%v', but was expected to be equal or greater", v, value)
		}

		return nil
	}
}

func TestAccDockerContainer_cdi_devices(t *testing.T) {
	var c container.InspectResponse
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t); testAccCheckNvidiaGPURequired(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerDeviceCDIConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					resource.TestCheckResourceAttr("docker_container.foo", "device_requests.#", "1"),
				),
			},
		},
	})
}

func TestAccDockerContainer_gpus_all(t *testing.T) {
	var c container.InspectResponse
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t); testAccCheckNvidiaGPURequired(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerGpusAllConfig"),
				Check: resource.ComposeTestCheckFunc(
					testAccContainerRunning("docker_container.foo", &c),
					resource.TestCheckResourceAttr("docker_container.foo", "gpus", "all"),
				),
			},
		},
	})
}

func TestAccDockerContainer_gpus_and_cdi_conflict(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config:      loadTestConfiguration(t, RESOURCE, "docker_container", "testAccDockerContainerGpusAndCDIConfig"),
				ExpectError: regexp.MustCompile(`"device_requests": conflicts with gpus`),
			},
		},
	})
}
