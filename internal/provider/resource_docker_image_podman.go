package provider

import (
	"fmt"
	"strings"
)

const (
	// podmanLegacyBuildCannotRead is the reason why some build options do not reach the legacy builder of Podman.
	podmanLegacyBuildCannotRead = "the build endpoint of Podman cannot read the value sent by the Docker client"
	// podmanLegacyBuildHint tells how to get an image with the options the legacy builder of Podman lacks.
	podmanLegacyBuildHint = "Remove 'use_legacy_builder' and do not set DOCKER_BUILDKIT=0 to build the image with buildx"
)

// podmanLegacyBuildUnsupportedError returns an error if the build configuration uses attributes
// the legacy builder cannot handle on Podman, nil otherwise.
//
// The build endpoint of Podman is served by Buildah. There is no BuildKit in the engine, so there
// is no session which could provide secrets. The endpoint expects the query parameters 'ulimits',
// 'extrahosts' and 'securityopt' in another encoding than the one of the Docker client and rejects
// the request with "failed to parse query parameter". It ignores the parameters 'remote' and
// 'networkmode' without a notice: the image is built from the context in the request and its
// build containers use the network of the host.
func podmanLegacyBuildUnsupportedError(rawBuild map[string]interface{}) error {
	if secrets, ok := rawBuild["secrets"].([]interface{}); ok && len(secrets) > 0 {
		return fmt.Errorf("build secrets are not supported by the legacy builder on Podman. %s", podmanLegacyBuildHint)
	}

	unsupported := make([]string, 0, 5)
	reasons := make([]string, 0, 3)
	addReason := func(reason string) {
		for _, known := range reasons {
			if known == reason {
				return
			}
		}
		reasons = append(reasons, reason)
	}

	for _, attribute := range []string{"extra_hosts", "security_opt", "ulimit"} {
		if values, ok := rawBuild[attribute].([]interface{}); ok && len(values) > 0 {
			unsupported = append(unsupported, "'"+attribute+"'")
			addReason(podmanLegacyBuildCannotRead)
		}
	}
	if networkMode, ok := rawBuild["network_mode"].(string); ok && networkMode != "" && networkMode != "host" {
		unsupported = append(unsupported, fmt.Sprintf("'network_mode = \"%s\"'", networkMode))
		addReason("the build containers always use the network of the host")
	}
	if remoteContext, ok := rawBuild["remote_context"].(string); ok && remoteContext != "" {
		unsupported = append(unsupported, "'remote_context'")
		addReason("the image is always built from the 'context' directory")
	}
	if len(unsupported) == 0 {
		return nil
	}

	verb := "is"
	if len(unsupported) > 1 {
		verb = "are"
	}

	return fmt.Errorf("%s %s not supported by the legacy builder on Podman: %s. %s", strings.Join(unsupported, ", "), verb, strings.Join(reasons, "; "), podmanLegacyBuildHint)
}
