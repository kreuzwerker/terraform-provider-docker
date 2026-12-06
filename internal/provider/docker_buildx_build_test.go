package provider

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	controllerapi "github.com/docker/buildx/controller/pb"
	dockeropts "github.com/docker/cli/opts"
)

func testBuildAttributes(t *testing.T, ulimits []interface{}) map[string]interface{} {
	t.Helper()

	buildContext := t.TempDir()
	if err := os.WriteFile(filepath.Join(buildContext, "Dockerfile"), []byte("FROM scratch\n"), 0o600); err != nil {
		t.Fatalf("failed to write Dockerfile: %s", err)
	}

	return map[string]interface{}{
		"context":    buildContext,
		"dockerfile": "Dockerfile",
		"tag":        []interface{}{},
		"builder":    "",
		"ulimit":     ulimits,
	}
}

func TestMapBuildAttributesToBuildOptions_ulimits(t *testing.T) {
	options, err := mapBuildAttributesToBuildOptions(testBuildAttributes(t, []interface{}{
		map[string]interface{}{"name": "nofile", "soft": 1024, "hard": 2048},
		map[string]interface{}{"name": "nproc", "soft": 512, "hard": 512},
	}), "tftest-ulimits:1.0", nil)
	if err != nil {
		t.Fatalf("failed to map build attributes: %s", err)
	}

	expected := map[string]*controllerapi.Ulimit{
		"nofile": {Name: "nofile", Soft: 1024, Hard: 2048},
		"nproc":  {Name: "nproc", Soft: 512, Hard: 512},
	}
	controllerUlimits := dockerUlimitToControllerUlimit(options.ulimits)
	if len(controllerUlimits.Values) != len(expected) {
		t.Fatalf("expected %d ulimits, got %#v", len(expected), controllerUlimits.Values)
	}
	for name, ulimit := range expected {
		got := controllerUlimits.Values[name]
		if got == nil || got.Name != ulimit.Name || got.Soft != ulimit.Soft || got.Hard != ulimit.Hard {
			t.Fatalf("expected ulimit %#v, got %#v", ulimit, got)
		}
	}
}

func TestMapBuildAttributesToBuildOptions_noUlimits(t *testing.T) {
	options, err := mapBuildAttributesToBuildOptions(testBuildAttributes(t, []interface{}{}), "tftest-ulimits:1.0", nil)
	if err != nil {
		t.Fatalf("failed to map build attributes: %s", err)
	}

	if controllerUlimits := dockerUlimitToControllerUlimit(options.ulimits); len(controllerUlimits.Values) != 0 {
		t.Fatalf("expected no ulimits, got %#v", controllerUlimits.Values)
	}
}

func TestMapBuildAttributesToBuildOptions_invalidUlimit(t *testing.T) {
	_, err := mapBuildAttributesToBuildOptions(testBuildAttributes(t, []interface{}{
		map[string]interface{}{"name": "notalimit", "soft": 1, "hard": 2},
	}), "tftest-ulimits:1.0", nil)
	if err == nil || !strings.Contains(err.Error(), "invalid ulimit 'notalimit'") {
		t.Fatalf("expected an error about the invalid ulimit, got: %v", err)
	}
}

func TestDockerUlimitToControllerUlimit_nil(t *testing.T) {
	if controllerUlimits := dockerUlimitToControllerUlimit(nil); !reflect.DeepEqual(controllerUlimits.Values, map[string]*controllerapi.Ulimit{}) {
		t.Fatalf("expected no ulimits, got %#v", controllerUlimits.Values)
	}

	if controllerUlimits := dockerUlimitToControllerUlimit(dockeropts.NewUlimitOpt(nil)); len(controllerUlimits.Values) != 0 {
		t.Fatalf("expected no ulimits, got %#v", controllerUlimits.Values)
	}
}
