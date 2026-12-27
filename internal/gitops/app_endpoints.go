package gitops

import (
	"fmt"

	"github.com/qlab-platform/qlab-core/internal/workloads/endpoints"
)

type appEndpoint struct {
	Port int
	Path string
}

func (cfg deploymentFile) endpoints(container, meta M) error {
	for _, p := range []struct {
		key, path         string
		endpoint          *appEndpoint
		period, threshold int
	}{
		{"livenessProbe", "/health", cfg.Health, 10, 3},
		{"readinessProbe", "/ready", cfg.Ready, 5, 3},
		{"startupProbe", "/startup", cfg.Startup, 5, 60},
	} {
		if p.endpoint == nil {
			continue
		}
		port, path := p.endpoint.Port, p.endpoint.Path
		if port == 0 {
			port = cfg.Port
		}
		if path == "" {
			path = p.path
		}
		if !endpoints.Valid(port, path) {
			return fmt.Errorf("invalid %s port or path", p.key)
		}
		container[p.key] = M{"httpGet": M{"port": port, "path": path}, "periodSeconds": p.period, "failureThreshold": p.threshold, "timeoutSeconds": 2}
	}
	if cfg.Metrics != nil {
		port, path := cfg.Metrics.Port, cfg.Metrics.Path
		if path == "" {
			path = "/metrics"
		}
		if !endpoints.Valid(port, path) || port == cfg.Port {
			return fmt.Errorf("metrics requires a separate port (1..65535) and a local HTTP path")
		}
		container["ports"] = append(container["ports"].([]M), M{"name": "metrics", "containerPort": port})
		meta["annotations"] = M{endpoints.ScrapePath: path}
	}
	return nil
}
