package workloads

import (
	"errors"
	"regexp"

	"github.com/qlab-platform/qlab-core/internal/config"
	"github.com/qlab-platform/qlab-core/internal/manifests"
	"github.com/qlab-platform/qlab-core/internal/registry"
	"github.com/qlab-platform/qlab-core/internal/tenants"
	"github.com/qlab-platform/qlab-core/internal/workloads/endpoints"
	"gopkg.in/yaml.v3"
)

type M = map[string]any

var imageRef = regexp.MustCompile(`^[a-z0-9.-]+/[a-z0-9._/-]+(:[a-zA-Z0-9._-]+|@sha256:[a-f0-9]{64})$`)

type Deployment struct {
	Metrics, Health, Ready, Startup *Endpoint
	Image                           string
	Port                            int
	Replicas                        *int
	LegacyOwners                    yaml.Node `yaml:"owners"` // Read existing deployments during migration only.
	Resources                       tenants.Resources
}

func RenderDeployment(domain, tenant, name string, b []byte) ([]M, error) {
	if !endpoints.Name.MatchString(tenant) || !endpoints.Name.MatchString(name) {
		return nil, errors.New("invalid name")
	}
	ns := "tenant-" + tenant
	var cfg Deployment
	if config.Decode(b, &cfg) != nil || cfg.Replicas == nil || *cfg.Replicas < 0 || *cfg.Replicas > 3 || cfg.Port < 1 || cfg.Port > 65535 || !imageRef.MatchString(cfg.Image) {
		return nil, errors.New("expected registry/image:tag, port and replicas (0..3)")
	}
	res, err := cfg.Resources.Manifest(false)
	if err != nil {
		return nil, err
	}
	app := "app-" + name
	labels := M{"app": app}
	sec := M{"allowPrivilegeEscalation": false, "capabilities": M{"drop": []string{"ALL"}}}
	container := M{"name": "app", "image": cfg.Image, "ports": []M{{"containerPort": cfg.Port, "name": "http"}}, "securityContext": sec, "resources": res}
	pod := M{"automountServiceAccountToken": false, "enableServiceLinks": false, "securityContext": M{"runAsNonRoot": true, "runAsUser": 101, "seccompProfile": M{"type": "RuntimeDefault"}}, "containers": []M{container}}
	local, err := registry.LocalImage(domain, tenant, cfg.Image)
	if err != nil {
		return nil, err
	}
	if local {
		container["imagePullPolicy"] = "Always"
		pod["imagePullSecrets"] = []M{{"name": registry.PullSecret}}
	}
	meta := M{"labels": labels}
	if err := cfg.endpoints(container, meta); err != nil {
		return nil, err
	}
	deployment := manifests.Object("apps/v1", "Deployment", ns, app, M{"replicas": *cfg.Replicas, "selector": M{"matchLabels": labels}, "template": M{"metadata": meta, "spec": pod}})
	service := manifests.Object("v1", "Service", ns, app, M{"selector": labels, "ports": []M{{"name": "http", "port": 80, "targetPort": cfg.Port}}})
	return []M{deployment, service}, nil
}
