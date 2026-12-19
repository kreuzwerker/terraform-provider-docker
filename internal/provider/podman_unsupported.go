package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

const (
	// podmanNoSwarmModeReason is the reason why the features of Docker Swarm are unsupported on Podman.
	podmanNoSwarmModeReason = "swarm mode is unavailable"
	// podmanNoPluginSupportReason is the reason why Docker plugins are unsupported on Podman.
	podmanNoPluginSupportReason = "Docker plugins are unavailable"
)

// podmanUnsupportedMessage is the message which is reported if a feature is used that
// Podman does not offer. The subject is the resource, data source or setting which is
// unsupported, e.g. 'docker_service' or `driver = "overlay" of docker_network`.
func podmanUnsupportedMessage(subject string, reason string) string {
	return fmt.Sprintf("%s is not supported when the provider is connected to Podman: %s", subject, reason)
}

// podmanUnsupportedError returns an error if the daemon of the resource is Podman and nil
// otherwise. It is called before a feature is used that the Docker compatible API of Podman
// lacks, so a clear error is reported instead of the opaque answer of the API.
// It is meant for a schema.CustomizeDiffFunc, so the error is reported at plan time.
func podmanUnsupportedError(ctx context.Context, d daemonSettings, meta interface{}, subject string, reason string) error {
	if !isPodman(ctx, d, meta) {
		return nil
	}

	return fmt.Errorf("%s", podmanUnsupportedMessage(subject, reason))
}

// podmanUnsupportedDiag is podmanUnsupportedError for the CRUD functions of a resource or a data source.
func podmanUnsupportedDiag(ctx context.Context, d daemonSettings, meta interface{}, subject string, reason string) diag.Diagnostics {
	if err := podmanUnsupportedError(ctx, d, meta, subject, reason); err != nil {
		return diag.FromErr(err)
	}

	return nil
}

// podmanUnsupportedCustomizeDiff returns a schema.CustomizeDiffFunc for a resource which is
// unsupported on Podman as a whole. It fails the plan, so nothing is applied half-way.
func podmanUnsupportedCustomizeDiff(subject string, reason string) schema.CustomizeDiffFunc {
	return func(ctx context.Context, d *schema.ResourceDiff, meta interface{}) error {
		return podmanUnsupportedError(ctx, d, meta, subject, reason)
	}
}
