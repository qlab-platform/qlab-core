package discovery

import (
	"github.com/qlab-platform/qlab-core/internal/manifests"

	"context"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/qlab-platform/qlab-core/internal/workloads/endpoints"

	corev1 "k8s.io/api/core/v1"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// HTTP service discovery only accepts addresses from Kubernetes PodStatus.
// The workload can choose a local path and port, never the scrape host.
type appTarget struct {
	Targets []string          `json:"targets"`
	Labels  map[string]string `json:"labels"`
}

func PodTarget(t string, p *corev1.Pod) (appTarget, bool) {
	path, app := p.Annotations[endpoints.ScrapePath], p.Labels["app"]
	if p.Namespace != "tenant-"+t || p.Status.Phase != corev1.PodRunning || p.DeletionTimestamp != nil || p.Spec.HostNetwork || net.ParseIP(p.Status.PodIP) == nil || !strings.HasPrefix(app, "app-") {
		return appTarget{}, false
	}
	for _, c := range p.Spec.Containers {
		if c.Name != "app" {
			continue
		}
		for _, port := range c.Ports {
			n := int(port.ContainerPort)
			if port.Name == "metrics" && endpoints.Valid(n, path) {
				return appTarget{[]string{net.JoinHostPort(p.Status.PodIP, strconv.Itoa(n))}, map[string]string{"tenant": t, "app": app, "pod": p.Name, "namespace": p.Namespace, "__metrics_path__": path}}, true
			}
		}
	}
	return appTarget{}, false
}

func Handler(client kubernetes.Interface, tenants []string) http.HandlerFunc {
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
				if target, ok := PodTarget(t, &pods.Items[i]); ok {
					targets = append(targets, target)
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(targets)
	}
}

const Scrape = `- job_name: applications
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

func AppMetricsIngress() M {
	peer := M{"namespaceSelector": M{"matchLabels": M{"kubernetes.io/metadata.name": selfNS}}, "podSelector": M{"matchLabels": M{"app": "prom-qlab"}}}
	return M{"from": []M{peer}, "ports": []M{{"port": "metrics", "protocol": "TCP"}}}
}

func AppMetricsEgress(t string) M {
	return M{"toEndpoints": []M{{"matchLabels": M{"k8s:io.kubernetes.pod.namespace": "tenant-" + t}, "matchExpressions": []M{{"key": "app", "operator": "Exists"}}}},
		"toPorts": []M{{"ports": []M{{"port": "metrics", "protocol": "TCP"}}}}}
}

const selfNS = manifests.SelfNS

type M = manifests.M
