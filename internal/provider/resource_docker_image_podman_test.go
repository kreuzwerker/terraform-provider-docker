package provider

import (
	"strings"
	"testing"
)

func TestPodmanLegacyBuildUnsupportedError(t *testing.T) {
	ulimit := []interface{}{map[string]interface{}{"name": "nofile", "soft": 1024, "hard": 2048}}
	secret := []interface{}{map[string]interface{}{"id": "token", "env": "TOKEN"}}

	for name, test := range map[string]struct {
		build    map[string]interface{}
		expected string
	}{
		"nothing configured": {
			build: map[string]interface{}{},
		},
		"empty values": {
			build: map[string]interface{}{
				"secrets":      []interface{}{},
				"ulimit":       []interface{}{},
				"extra_hosts":  []interface{}{},
				"security_opt": []interface{}{},
				"build_args":   map[string]interface{}{"FOO": "bar"},
			},
		},
		"secrets": {
			build:    map[string]interface{}{"secrets": secret},
			expected: "build secrets are not supported by the legacy builder on Podman",
		},
		"secrets win": {
			build:    map[string]interface{}{"secrets": secret, "ulimit": ulimit},
			expected: "build secrets are not supported by the legacy builder on Podman",
		},
		"ulimit": {
			build:    map[string]interface{}{"ulimit": ulimit},
			expected: "'ulimit' is not supported by the legacy builder on Podman",
		},
		"extra_hosts": {
			build:    map[string]interface{}{"extra_hosts": []interface{}{"registry.local:10.0.0.1"}},
			expected: "'extra_hosts' is not supported by the legacy builder on Podman",
		},
		"security_opt": {
			build:    map[string]interface{}{"security_opt": []interface{}{"seccomp=unconfined"}},
			expected: "'security_opt' is not supported by the legacy builder on Podman",
		},
		"network_mode host": {
			build: map[string]interface{}{"network_mode": "host"},
		},
		"network_mode none": {
			build:    map[string]interface{}{"network_mode": "none"},
			expected: `'network_mode = "none"' is not supported by the legacy builder on Podman: the build containers always use the network of the host`,
		},
		"remote_context": {
			build:    map[string]interface{}{"remote_context": "https://github.com/kreuzwerker/terraform-provider-docker.git", "network_mode": ""},
			expected: "'remote_context' is not supported by the legacy builder on Podman: the image is always built from the 'context' directory",
		},
		"several reasons": {
			build: map[string]interface{}{
				"ulimit":         ulimit,
				"network_mode":   "bridge",
				"remote_context": "https://example.com/context.tar.gz",
			},
			expected: `'ulimit', 'network_mode = "bridge"', 'remote_context' are not supported by the legacy builder on Podman: the build endpoint of Podman cannot read the value sent by the Docker client; the build containers always use the network of the host; the image is always built from the 'context' directory`,
		},
		"several": {
			build: map[string]interface{}{
				"ulimit":       ulimit,
				"extra_hosts":  []interface{}{"registry.local:10.0.0.1"},
				"security_opt": []interface{}{"seccomp=unconfined"},
			},
			expected: "'extra_hosts', 'security_opt', 'ulimit' are not supported by the legacy builder on Podman",
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := podmanLegacyBuildUnsupportedError(test.build)
			if test.expected == "" {
				if err != nil {
					t.Fatalf("expected no error, got: %s", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected an error containing '%s', got none", test.expected)
			}
			if !strings.HasPrefix(err.Error(), test.expected) {
				t.Fatalf("expected an error starting with '%s', got: %s", test.expected, err)
			}
			if !strings.Contains(err.Error(), "buildx") {
				t.Fatalf("expected the error to point to buildx, got: %s", err)
			}
		})
	}
}
