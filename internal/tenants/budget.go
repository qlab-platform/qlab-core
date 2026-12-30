package tenants

import (
	"errors"
	"fmt"
	"regexp"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/qlab-platform/qlab-core/internal/config"
	"github.com/qlab-platform/qlab-core/internal/manifests"
)

type Capacity struct {
	CPU    string
	Memory string
}
type Resources struct {
	Requests Capacity
	Limits   Capacity
}

var (
	cpuFormat    = regexp.MustCompile(`^([1-9][0-9]{0,8}m|[0-9]{1,6}([.][0-9]{1,3})?)$`)
	memoryFormat = regexp.MustCompile(`^[1-9][0-9]{0,8}(Mi|Gi)$`)
)

func quantities(c Capacity) (resource.Quantity, resource.Quantity, error) {
	cpu, e1 := resource.ParseQuantity(c.CPU)
	mem, e2 := resource.ParseQuantity(c.Memory)
	if e1 != nil || !cpuFormat.MatchString(c.CPU) || cpu.Sign() <= 0 {
		return cpu, mem, errors.New("cpu must be positive cores or millicores (e.g. 2 or 500m)")
	}
	if e2 != nil || !memoryFormat.MatchString(c.Memory) || mem.Sign() <= 0 {
		return cpu, mem, errors.New("memory must be a positive integer in Mi or Gi")
	}
	return cpu, mem, nil
}

func (r Resources) Requirements(database bool) (corev1.ResourceRequirements, error) {
	defaults := Resources{Requests: Capacity{"20m", "32Mi"}, Limits: Capacity{"500m", "256Mi"}}
	if database {
		defaults = Resources{Requests: Capacity{"100m", "256Mi"}, Limits: Capacity{"500m", "512Mi"}}
	}
	if r.Limits == (Capacity{}) {
		r.Limits = defaults.Limits
	}
	cpu, mem, err := quantities(r.Limits)
	if err != nil {
		return corev1.ResourceRequirements{}, fmt.Errorf("limits: %w", err)
	}
	auto := r.Requests == (Capacity{})
	if auto {
		r.Requests = defaults.Requests
	}
	reqCPU, reqMem, err := quantities(r.Requests)
	if err != nil {
		return corev1.ResourceRequirements{}, fmt.Errorf("requests: %w", err)
	}
	if auto {
		if reqCPU.Cmp(cpu) > 0 {
			reqCPU = cpu
		}
		if reqMem.Cmp(mem) > 0 {
			reqMem = mem
		}
	}
	if reqCPU.Cmp(cpu) > 0 || reqMem.Cmp(mem) > 0 {
		return corev1.ResourceRequirements{}, errors.New("requests exceed limits")
	}
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: reqCPU, corev1.ResourceMemory: reqMem},
		Limits:   corev1.ResourceList{corev1.ResourceCPU: cpu, corev1.ResourceMemory: mem},
	}, nil
}

// CloudNativePG consumes resource quantities as strings in its custom resource.
func (r Resources) DatabaseManifest() (M, error) {
	res, err := r.Requirements(true)
	if err != nil {
		return nil, err
	}
	quantities := func(list corev1.ResourceList) M {
		return M{"cpu": list.Cpu().String(), "memory": list.Memory().String()}
	}
	return M{"requests": quantities(res.Requests), "limits": quantities(res.Limits)}, nil
}

// Always emit the quota, including for a new tenant with no database requests.
func ComputeQuota(tenant string, raw []byte) (M, error) {
	var cfg struct {
		CPU     string
		Memory  string
		Storage int `yaml:"storageGi"`
	}
	// A missing tenant directory or budget never grants capacity.
	hard := M{"limits.cpu": "0", "limits.memory": "0", "requests.cpu": "0", "requests.memory": "0", "requests.storage": "0"}
	if raw == nil {
		for _, key := range []string{"pods", "persistentvolumeclaims", "count/deployments.apps", "count/ingresses.networking.k8s.io", "count/clusters.postgresql.cnpg.io", "services"} {
			hard[key] = "0"
		}
	} else {
		cfg.Storage = 12
		if config.Decode(raw, &cfg) != nil {
			return nil, errors.New("expected cpu, memory and optional storageGi")
		}
		if cfg.Storage < 0 {
			return nil, errors.New("storageGi cannot be negative")
		}
		cpu, mem, err := quantities(Capacity{cfg.CPU, cfg.Memory})
		if err != nil {
			return nil, err
		}
		hard["requests.cpu"], hard["limits.cpu"] = cpu.String(), cpu.String()
		hard["requests.memory"], hard["limits.memory"] = mem.String(), mem.String()
		storage, err := resource.ParseQuantity(fmt.Sprintf("%dGi", cfg.Storage))
		if err != nil || storage.Value()>>30 != int64(cfg.Storage) {
			return nil, errors.New("invalid storageGi")
		}
		hard["requests.storage"] = storage.String()
	}
	q := manifests.Object("v1", "ResourceQuota", "tenant-"+tenant, "compute", M{"hard": hard})
	q["metadata"].(M)["annotations"] = M{"argocd.argoproj.io/sync-wave": "-1"}
	return q, nil
}
func DefaultLimits(ns string) M {
	limits := M{"limits": []M{{"type": "Container", "default": M{"cpu": "500m", "memory": "512Mi", "ephemeral-storage": "512Mi"}, "defaultRequest": M{"cpu": "20m", "memory": "32Mi", "ephemeral-storage": "16Mi"}}}}
	return manifests.Object("v1", "LimitRange", ns, "container-defaults", limits)
}
