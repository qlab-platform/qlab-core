package gitops

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

type appEndpoint struct {
	Port int
	Path string
}

const scrapePath = "qlab.io/metrics-path"

var endpointPath = regexp.MustCompile(`^/[a-zA-Z0-9._/-]*$`)

func validEndpoint(port int, path string) bool {
	return port > 0 && port <= 65535 && len(path) <= 256 && endpointPath.MatchString(path) && !strings.Contains(path, "//") && !strings.Contains(path, "..")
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
		if !validEndpoint(port, path) {
			return fmt.Errorf("invalid %s port or path", p.key)
		}
		container[p.key] = M{"httpGet": M{"port": port, "path": path}, "periodSeconds": p.period, "failureThreshold": p.threshold, "timeoutSeconds": 2}
	}
	if cfg.Metrics != nil {
		port, path := cfg.Metrics.Port, cfg.Metrics.Path
		if path == "" {
			path = "/metrics"
		}
		if !validEndpoint(port, path) || port == cfg.Port {
			return fmt.Errorf("metrics requires a separate port (1..65535) and a local HTTP path")
		}
		container["ports"] = append(container["ports"].([]M), M{"name": "metrics", "containerPort": port})
		meta["annotations"] = M{scrapePath: path}
	}
	return nil
}

// HTTP service discovery only accepts addresses from Kubernetes PodStatus.
// The workload can choose a local path and port, never the scrape host.
type appTarget struct {
	Targets []string          `json:"targets"`
	Labels  map[string]string `json:"labels"`
}

func podTarget(t string, p *corev1.Pod) (appTarget, bool) {
	path, app := p.Annotations[scrapePath], p.Labels["app"]
	if p.Namespace != "tenant-"+t || p.Status.Phase != corev1.PodRunning || p.DeletionTimestamp != nil || p.Spec.HostNetwork || net.ParseIP(p.Status.PodIP) == nil || !strings.HasPrefix(app, "app-") {
		return appTarget{}, false
	}
	for _, c := range p.Spec.Containers {
		if c.Name != "app" {
			continue
		}
		for _, port := range c.Ports {
			n := int(port.ContainerPort)
			if port.Name == "metrics" && validEndpoint(n, path) {
				return appTarget{[]string{net.JoinHostPort(p.Status.PodIP, strconv.Itoa(n))}, map[string]string{"tenant": t, "app": app, "pod": p.Name, "namespace": p.Namespace, "__metrics_path__": path}}, true
			}
		}
	}
	return appTarget{}, false
}

func appDiscovery(client kubernetes.Interface, tenants []string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		targets := []appTarget{}
		for _, t := range tenants {
			pods, err := client.CoreV1().Pods("tenant-"+t).List(ctx, metav1.ListOptions{LabelSelector: "app"})
			if err != nil {
				http.Error(w, "pod discovery unavailable", 503)
				return
			}
			for i := range pods.Items {
				if target, ok := podTarget(t, &pods.Items[i]); ok {
					targets = append(targets, target)
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(targets)
	}
}

const appScrape = `- job_name: applications
  http_sd_configs:
  - url: http://127.0.0.1:9102/targets
    refresh_interval: 30s
  follow_redirects: false
  honor_labels: false
  honor_timestamps: false
  body_size_limit: 2MB
  sample_limit: 2000
  label_limit: 40
  label_value_length_limit: 512
  metric_relabel_configs:
  - source_labels: [__name__]
    regex: 'qlab_.*|ALERTS.*|up|scrape_.*'
    action: drop
`

func appMetricsIngress() M {
	peer := M{"namespaceSelector": M{"matchLabels": M{"kubernetes.io/metadata.name": selfNS}}, "podSelector": M{"matchLabels": M{"app": "prom-qlab"}}}
	return M{"from": []M{peer}, "ports": []M{{"port": "metrics", "protocol": "TCP"}}}
}

func appMetricsEgress(t string) M {
	return M{"toEndpoints": []M{{"matchLabels": M{"k8s:io.kubernetes.pod.namespace": "tenant-" + t}, "matchExpressions": []M{{"key": "app", "operator": "Exists"}}}},
		"toPorts": []M{{"ports": []M{{"port": "metrics", "protocol": "TCP"}}}}}
}
