package provider

import (
	"context"
	"net/http"
	"testing"

	"github.com/docker/docker/api/types/filters"
)

func TestPruneBuildCache(t *testing.T) {
	ctx := context.Background()
	pruneFilters := filters.NewArgs(filters.Arg("label", "app=demo"))

	t.Run("Should prune the build cache of Docker", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.41", dockerVersionResponse, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"CachesDeleted":["a","b"],"SpaceReclaimed":42}`))
		})
		providerConfig, dockerClient := engine.client(t)

		report, err := pruneBuildCache(ctx, dockerClient, providerConfig.IsPodman(ctx), pruneFilters)
		if err != nil {
			t.Fatalf("expected no error, got %s", err)
		}
		if len(report.CachesDeleted) != 2 || report.SpaceReclaimed != 42 {
			t.Fatalf("unexpected report: %#v", report)
		}
		assertRequests(t, engine.recordedRequests(), "POST /v1.41/build/prune?filters=%7B%22label%22%3A%7B%22app%3Ddemo%22%3Atrue%7D%7D")
	})

	// Podman answers the request with 404, which failed the action after everything else was pruned
	t.Run("Should not ask Podman to prune a build cache", func(t *testing.T) {
		engine := newFakeEngineAPI(t, "1.41", podmanVersionResponse, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"cause":"not found","message":"Not Found","response":404}`))
		})
		providerConfig, dockerClient := engine.client(t)

		report, err := pruneBuildCache(ctx, dockerClient, providerConfig.IsPodman(ctx), pruneFilters)
		if err != nil {
			t.Fatalf("expected no error, got %s", err)
		}
		if len(report.CachesDeleted) != 0 || report.SpaceReclaimed != 0 {
			t.Fatalf("expected an empty report, got %#v", report)
		}
		assertRequests(t, engine.recordedRequests())
	})
}

func TestParseSystemPruneFilterExpressions(t *testing.T) {
	t.Run("valid filters", func(t *testing.T) {
		result, err := parseSystemPruneFilterExpressions([]string{
			"label=app=demo",
			"until=24h",
		})
		if err != nil {
			t.Fatalf("parseSystemPruneFilterExpressions returned error: %s", err)
		}

		labels := result.Get("label")
		if len(labels) != 1 || labels[0] != "app=demo" {
			t.Fatalf("expected label filter app=demo, got %#v", labels)
		}

		untilValues := result.Get("until")
		if len(untilValues) != 1 || untilValues[0] != "24h" {
			t.Fatalf("expected until filter 24h, got %#v", untilValues)
		}
	})

	t.Run("invalid filter without separator", func(t *testing.T) {
		_, err := parseSystemPruneFilterExpressions([]string{"invalid-filter"})
		if err == nil {
			t.Fatalf("expected error for invalid filter expression")
		}
	})

	t.Run("invalid empty key", func(t *testing.T) {
		_, err := parseSystemPruneFilterExpressions([]string{"=value"})
		if err == nil {
			t.Fatalf("expected error for filter with empty key")
		}
	})
}
