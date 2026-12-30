package workloads

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/qlab-platform/qlab-core/internal/workloads/endpoints"
)

type Endpoint struct {
	Port int
	Path string
}

func (cfg Deployment) endpoints(container *corev1.Container, metadata *meta.ObjectMeta) error {
	for _, p := range []struct {
		key, path         string
		endpoint          *Endpoint
		period, threshold int32
		target            **corev1.Probe
	}{
		{"livenessProbe", "/health", cfg.Health, 10, 3, &container.LivenessProbe},
		{"readinessProbe", "/ready", cfg.Ready, 5, 3, &container.ReadinessProbe},
		{"startupProbe", "/startup", cfg.Startup, 5, 60, &container.StartupProbe},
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
		*p.target = &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Port: intstr.FromInt(port), Path: path}}, PeriodSeconds: p.period, FailureThreshold: p.threshold, TimeoutSeconds: 2}
	}
	if cfg.Metrics != nil {
		port, path := cfg.Metrics.Port, cfg.Metrics.Path
		if path == "" {
			path = "/metrics"
		}
		if !endpoints.Valid(port, path) || port == cfg.Port {
			return fmt.Errorf("metrics requires a separate port (1..65535) and a local HTTP path")
		}
		container.Ports = append(container.Ports, corev1.ContainerPort{Name: "metrics", ContainerPort: int32(port)})
		metadata.Annotations = map[string]string{endpoints.ScrapePath: path}
	}
	return nil
}
