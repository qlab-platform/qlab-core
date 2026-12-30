package collector

import (
	"github.com/qlab-platform/qlab-core/internal/manifests"

	"github.com/qlab-platform/qlab-core/internal/observability/discovery"

	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/qlab-platform/qlab-core/internal/workloads/endpoints"

	"net/http"
	"os"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// Shared Prometheus scrapes a loopback exporter with read access to configured namespaces.
// Only numeric usage, workload and pod names are exposed, never spec/env/labels.
func ServeMetrics(tenant string) error {
	if !endpoints.Name.MatchString(tenant) {
		return errors.New("invalid tenant")
	}
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return err
	}
	cfg.Timeout = 6 * time.Second
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	if tenant == "qlab" {
		mux.HandleFunc("GET /targets", discovery.Handler(client, strings.Fields(os.Getenv("QLAB_TENANTS"))))
	}
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		var text string
		var err error
		if tenant == "qlab" {
			text, err = clusterMetrics(ctx, client)
			if raw, e := os.ReadFile("/run/qlab-host/metrics"); e == nil {
				text += string(raw)
			}
			// A failed namespace must not suppress healthy tenants.
			if part, e := namespaceMetrics(ctx, client, selfNS, "self"); e == nil {
				text += part
			}
			for _, t := range strings.Fields(os.Getenv("QLAB_TENANTS")) {
				part, e := metrics(ctx, client, t)
				if e != nil {
					text += fmt.Sprintf("qlab_metrics_available{tenant=%q} 0\n", t)
					continue
				}
				text += part
			}
			if text != "" {
				err = nil
			}
		} else {
			text, err = metrics(ctx, client, tenant)
		}
		if err != nil {
			http.Error(w, "Kubernetes metrics unavailable", 503)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		fmt.Fprint(w, text)
	})
	srv := http.Server{Addr: "127.0.0.1:9102", Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	return srv.ListenAndServe()
}

type metricItems struct {
	Items []struct {
		Metadata   struct{ Name string }
		Containers []struct{ Usage map[string]resource.Quantity }
	}
}

func metrics(ctx context.Context, c kubernetes.Interface, tenant string) (string, error) {
	return namespaceMetrics(ctx, c, "tenant-"+tenant, tenant)
}
func namespaceMetrics(ctx context.Context, c kubernetes.Interface, ns, tenant string) (string, error) {
	deps, err := c.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", err
	}
	pods, err := c.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", err
	}
	var out strings.Builder
	fmt.Fprintf(&out, "qlab_apps{tenant=%q} %d\n", tenant, len(deps.Items))
	fmt.Fprintf(&out, "qlab_pods{tenant=%q} %d\n", tenant, len(pods.Items))
	for _, d := range deps.Items {
		desired := int32(1)
		if d.Spec.Replicas != nil {
			desired = *d.Spec.Replicas
		}
		fmt.Fprintf(&out, "qlab_replicas_desired{tenant=%q,app=%q} %d\nqlab_replicas_ready{tenant=%q,app=%q} %d\n", tenant, d.Name, desired, tenant, d.Name, d.Status.ReadyReplicas)
	}
	apps := map[string]string{}
	for _, p := range pods.Items {
		app := p.Labels["app"]
		if app == "" {
			app = p.Labels["cnpg.io/cluster"]
		}
		if app == "" {
			app = p.Name
		}
		apps[p.Name] = app
		if ns == selfNS {
			for _, container := range p.Spec.Containers {
				for kind, res := range map[string]map[corev1.ResourceName]resource.Quantity{"requests": container.Resources.Requests, "limits": container.Resources.Limits} {
					cpu, mem := res["cpu"], res["memory"]
					fmt.Fprintf(&out, "qlab_%s_cpu_cores{app=%q,pod=%q,container=%q} %g\nqlab_%s_memory_bytes{app=%q,pod=%q,container=%q} %d\n", kind, app, p.Name, container.Name, cpu.AsApproximateFloat64(), kind, app, p.Name, container.Name, mem.Value())
				}
			}
		}
		ready := 0
		for _, condition := range p.Status.Conditions {
			if condition.Type == "Ready" && condition.Status == "True" {
				ready = 1
			}
		}
		fmt.Fprintf(&out, "qlab_pod_ready{tenant=%q,app=%q,pod=%q} %d\n", tenant, app, p.Name, ready)
		var restarts int64
		for _, s := range p.Status.ContainerStatuses {
			restarts += int64(s.RestartCount)
		}
		fmt.Fprintf(&out, "qlab_restarts_total{tenant=%q,app=%q,pod=%q} %d\n", tenant, app, p.Name, restarts)
	}
	raw, err := c.CoreV1().RESTClient().Get().AbsPath("/apis/metrics.k8s.io/v1beta1/namespaces/"+ns+"/pods").SetHeader("Accept", "application/json").DoRaw(ctx)
	var list metricItems
	if err != nil || json.Unmarshal(raw, &list) != nil {
		fmt.Fprintf(&out, "qlab_metrics_available{tenant=%q} 0\n", tenant)
		return formatNamespace(ns, out.String()), nil
	}
	fmt.Fprintf(&out, "qlab_metrics_available{tenant=%q} 1\n", tenant)
	for _, p := range list.Items {
		app, ok := apps[p.Metadata.Name]
		if !ok {
			continue
		}
		var cores float64
		var memory int64
		for _, cont := range p.Containers {
			cpu, mem := cont.Usage["cpu"], cont.Usage["memory"]
			cores += cpu.AsApproximateFloat64()
			memory += mem.Value()
		}
		fmt.Fprintf(&out, "qlab_cpu_cores{tenant=%q,app=%q,pod=%q} %g\nqlab_memory_bytes{tenant=%q,app=%q,pod=%q} %d\n", tenant, app, p.Metadata.Name, cores, tenant, app, p.Metadata.Name, memory)
	}
	return formatNamespace(ns, out.String()), nil
}

func clusterMetrics(ctx context.Context, c kubernetes.Interface) (string, error) {
	nodes, err := c.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", err
	}
	raw, err := c.CoreV1().RESTClient().Get().AbsPath("/apis/metrics.k8s.io/v1beta1/nodes").SetHeader("Accept", "application/json").DoRaw(ctx)
	if err != nil {
		return "", err
	}
	var list struct {
		Items []struct{ Usage map[string]resource.Quantity }
	}
	if err = json.Unmarshal(raw, &list); err != nil {
		return "", err
	}
	var usage, capacity float64
	var used, total int64
	for _, node := range nodes.Items {
		capacity += node.Status.Capacity.Cpu().AsApproximateFloat64()
		total += node.Status.Capacity.Memory().Value()
	}
	for _, item := range list.Items {
		cpu, mem := item.Usage["cpu"], item.Usage["memory"]
		usage += cpu.AsApproximateFloat64()
		used += mem.Value()
	}
	if len(list.Items) != len(nodes.Items) {
		return "", errors.New("incomplete node metrics")
	}
	return fmt.Sprintf("qlab_cluster_cpu_cores %g\nqlab_cluster_cpu_capacity %g\nqlab_cluster_memory_bytes %d\nqlab_cluster_memory_capacity %d\n", usage, capacity, used, total), nil
}

func formatNamespace(ns, text string) string {
	if ns != selfNS {
		return text
	}
	// Keep self series out of tenant aggregates, including a tenant named self.
	var out strings.Builder
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "qlab_") {
			out.WriteString(strings.Replace(strings.Replace(line, "qlab_", "qlab_self_", 1), "tenant=\"self\"", "namespace=\"qlab-self\"", 1))
			out.WriteByte('\n')
		}
	}
	return out.String()
}

const selfNS = manifests.SelfNS
