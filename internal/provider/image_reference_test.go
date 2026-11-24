package provider

import "testing"

func TestNormalizeImageName(t *testing.T) {
	testCases := []struct {
		name      string
		imageName string
		expected  string
	}{
		{name: "Should add registry, namespace and tag to a short name", imageName: "nginx", expected: "docker.io/library/nginx:latest"},
		{name: "Should add registry and namespace to a short name with tag", imageName: "nginx:1.19.1", expected: "docker.io/library/nginx:1.19.1"},
		{name: "Should add the registry to a name with namespace", imageName: "grafana/grafana:9.0.0", expected: "docker.io/grafana/grafana:9.0.0"},
		{name: "Should keep a fully qualified name", imageName: "docker.io/library/nginx:1.19.1", expected: "docker.io/library/nginx:1.19.1"},
		{name: "Should add the tag to a fully qualified name", imageName: "docker.io/library/nginx", expected: "docker.io/library/nginx:latest"},
		{name: "Should keep a private registry with port", imageName: "127.0.0.1:15000/tftest-service:v1", expected: "127.0.0.1:15000/tftest-service:v1"},
		{name: "Should keep the localhost prefix of locally built images", imageName: "localhost/tftest-service", expected: "localhost/tftest-service:latest"},
		{
			name:      "Should not add a tag to a name with digest",
			imageName: "nginx@sha256:36b74457bccb56fbf8b05f79c85569501b721d4db813b684391d63e02287c0b2",
			expected:  "docker.io/library/nginx@sha256:36b74457bccb56fbf8b05f79c85569501b721d4db813b684391d63e02287c0b2",
		},
		{
			name:      "Should keep tag and digest",
			imageName: "nginx:1.19.1@sha256:36b74457bccb56fbf8b05f79c85569501b721d4db813b684391d63e02287c0b2",
			expected:  "docker.io/library/nginx:1.19.1@sha256:36b74457bccb56fbf8b05f79c85569501b721d4db813b684391d63e02287c0b2",
		},
		{
			name:      "Should return an image ID unchanged",
			imageName: "sha256:8336f9f1d0946781f428a155536995f0d8a31209d65997e2a379a23e7a441b78",
			expected:  "sha256:8336f9f1d0946781f428a155536995f0d8a31209d65997e2a379a23e7a441b78",
		},
		{name: "Should return an invalid name unchanged", imageName: "foobar//nginx:1.19.1", expected: "foobar//nginx:1.19.1"},
		{name: "Should return an empty name unchanged", imageName: "", expected: ""},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if actual := normalizeImageName(tc.imageName); actual != tc.expected {
				t.Fatalf("expected '%s', got '%s'", tc.expected, actual)
			}
		})
	}
}

func TestImageNamesEqual(t *testing.T) {
	testCases := []struct {
		name     string
		a        string
		b        string
		expected bool
	}{
		{name: "Should match the Docker and the Podman spelling", a: "busybox:1.35.0", b: "docker.io/library/busybox:1.35.0", expected: true},
		{name: "Should match the implicit latest tag", a: "busybox", b: "docker.io/library/busybox:latest", expected: true},
		{name: "Should match the legacy Docker Hub domain", a: "index.docker.io/library/busybox", b: "busybox:latest", expected: true},
		{name: "Should not match different tags", a: "busybox:1.35.0", b: "docker.io/library/busybox:1.34.0", expected: false},
		{name: "Should not match different registries", a: "busybox:1.35.0", b: "localhost/busybox:1.35.0", expected: false},
		{name: "Should not match different repositories", a: "nginx", b: "docker.io/library/nginx-unprivileged", expected: false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if actual := imageNamesEqual(tc.a, tc.b); actual != tc.expected {
				t.Fatalf("expected %t for '%s' and '%s', got %t", tc.expected, tc.a, tc.b, actual)
			}
		})
	}
}

func TestImageRepositoryAndDigest(t *testing.T) {
	testCases := []struct {
		name               string
		imageName          string
		expectedRepository string
		expectedValid      bool
		expectedDigest     string
	}{
		{name: "Should qualify a short name", imageName: "nginx:1.19.1", expectedRepository: "docker.io/library/nginx", expectedValid: true},
		{name: "Should keep a registry with port", imageName: "127.0.0.1:15000/nginx:1.19.1", expectedRepository: "127.0.0.1:15000/nginx", expectedValid: true},
		{
			name:               "Should split off the digest",
			imageName:          "docker.io/library/nginx@sha256:36b74457bccb56fbf8b05f79c85569501b721d4db813b684391d63e02287c0b2",
			expectedRepository: "docker.io/library/nginx",
			expectedValid:      true,
			expectedDigest:     "sha256:36b74457bccb56fbf8b05f79c85569501b721d4db813b684391d63e02287c0b2",
		},
		{
			name:               "Should split off tag and digest",
			imageName:          "nginx:1.19.1@sha256:36b74457bccb56fbf8b05f79c85569501b721d4db813b684391d63e02287c0b2",
			expectedRepository: "docker.io/library/nginx",
			expectedValid:      true,
			expectedDigest:     "sha256:36b74457bccb56fbf8b05f79c85569501b721d4db813b684391d63e02287c0b2",
		},
		{name: "Should reject an image ID", imageName: "sha256:8336f9f1d0946781f428a155536995f0d8a31209d65997e2a379a23e7a441b78"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			repository, valid := imageRepository(tc.imageName)
			if repository != tc.expectedRepository || valid != tc.expectedValid {
				t.Fatalf("expected repository '%s' (valid: %t), got '%s' (valid: %t)", tc.expectedRepository, tc.expectedValid, repository, valid)
			}
			if digest := imageDigest(tc.imageName); digest != tc.expectedDigest {
				t.Fatalf("expected digest '%s', got '%s'", tc.expectedDigest, digest)
			}
		})
	}
}

func TestIsFamiliarImageName(t *testing.T) {
	testCases := []struct {
		imageName string
		expected  bool
	}{
		{imageName: "nginx", expected: true},
		{imageName: "nginx:1.19.1", expected: true},
		{imageName: "grafana/grafana:9.0.0", expected: true},
		{imageName: "nginx@sha256:36b74457bccb56fbf8b05f79c85569501b721d4db813b684391d63e02287c0b2", expected: true},
		{imageName: "docker.io/library/nginx:1.19.1", expected: false},
		{imageName: "docker.io/grafana/grafana", expected: false},
		{imageName: "library/nginx", expected: false},
		{imageName: "localhost/nginx", expected: false},
		{imageName: "127.0.0.1:15000/nginx:1.19.1", expected: false},
		{imageName: "sha256:8336f9f1d0946781f428a155536995f0d8a31209d65997e2a379a23e7a441b78", expected: false},
	}

	for _, tc := range testCases {
		t.Run(tc.imageName, func(t *testing.T) {
			if actual := isFamiliarImageName(tc.imageName); actual != tc.expected {
				t.Fatalf("expected %t for '%s', got %t", tc.expected, tc.imageName, actual)
			}
		})
	}
}

func TestFamiliarizeRepoDigest(t *testing.T) {
	testCases := []struct {
		repoDigest string
		expected   string
	}{
		{
			repoDigest: "docker.io/library/nginx@sha256:36b74457bccb56fbf8b05f79c85569501b721d4db813b684391d63e02287c0b2",
			expected:   "nginx@sha256:36b74457bccb56fbf8b05f79c85569501b721d4db813b684391d63e02287c0b2",
		},
		{
			repoDigest: "docker.io/grafana/grafana@sha256:36b74457bccb56fbf8b05f79c85569501b721d4db813b684391d63e02287c0b2",
			expected:   "grafana/grafana@sha256:36b74457bccb56fbf8b05f79c85569501b721d4db813b684391d63e02287c0b2",
		},
		{
			repoDigest: "nginx@sha256:36b74457bccb56fbf8b05f79c85569501b721d4db813b684391d63e02287c0b2",
			expected:   "nginx@sha256:36b74457bccb56fbf8b05f79c85569501b721d4db813b684391d63e02287c0b2",
		},
		{
			repoDigest: "127.0.0.1:15000/nginx@sha256:a5a1e8e5148de5ebc9697b64e4edb2296b5aac1f05def82efdc00ccb7b457171",
			expected:   "127.0.0.1:15000/nginx@sha256:a5a1e8e5148de5ebc9697b64e4edb2296b5aac1f05def82efdc00ccb7b457171",
		},
		{repoDigest: "not//valid", expected: "not//valid"},
	}

	for _, tc := range testCases {
		t.Run(tc.repoDigest, func(t *testing.T) {
			if actual := familiarizeRepoDigest(tc.repoDigest); actual != tc.expected {
				t.Fatalf("expected '%s', got '%s'", tc.expected, actual)
			}
		})
	}
}
