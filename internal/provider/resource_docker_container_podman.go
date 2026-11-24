package provider

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// podmanFirstVersionWithContainerUpdate is the first major version of Podman which
// implements the endpoint to update the resources and the restart policy of a container.
const podmanFirstVersionWithContainerUpdate = 5

// containerUpdatableAttributes are the attributes of a container which are changed in place
// with the update endpoint of the engine.
var containerUpdatableAttributes = []string{
	"restart", "max_retry_count", "cpu_shares", "memory", "memory_reservation", "cpu_set", "memory_swap",
	"device_read_bps", "device_read_iops", "device_write_bps", "device_write_iops",
}

// podmanSupportsContainerUpdate returns true if the given version of Podman implements the endpoint
// to update a container. An unknown version is assumed to support it.
func podmanSupportsContainerUpdate(podmanVersion string) bool {
	major, err := strconv.Atoi(strings.SplitN(podmanVersionNumberRegexp.FindString(podmanVersion), ".", 2)[0])
	if err != nil {
		return true
	}

	return major >= podmanFirstVersionWithContainerUpdate
}

// resourceDockerContainerCustomizeDiff replaces a container instead of updating it in place if
// the engine is a version of Podman without the endpoint to update a container.
// Docker and newer versions of Podman are not affected.
func resourceDockerContainerCustomizeDiff(ctx context.Context, d *schema.ResourceDiff, meta interface{}) error {
	// nothing to update if the container is about to be created
	if d.Id() == "" {
		return nil
	}

	changed := make([]string, 0)
	for _, attribute := range containerUpdatableAttributes {
		if d.HasChange(attribute) {
			changed = append(changed, attribute)
		}
	}
	if len(changed) == 0 {
		return nil
	}

	providerConfig, ok := meta.(*ProviderConfig)
	if !ok || providerConfig == nil || !providerConfig.IsPodman(ctx) {
		return nil
	}
	podmanVersion := providerConfig.PodmanVersion(ctx)
	if podmanSupportsContainerUpdate(podmanVersion) {
		return nil
	}

	log.Printf("[DEBUG] Podman %s cannot update a container in place, forcing the replacement for: %s", podmanVersion, strings.Join(changed, ", "))
	for _, attribute := range changed {
		if err := d.ForceNew(attribute); err != nil {
			return fmt.Errorf("failed to force the replacement of the container for %s: %w", attribute, err)
		}
	}

	return nil
}
