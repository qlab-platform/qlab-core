package gitops

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/qlab-platform/qlab-core/internal/config"
	"github.com/qlab-platform/qlab-core/internal/manifests"
	"github.com/qlab-platform/qlab-core/internal/tenants"
	"github.com/qlab-platform/qlab-core/internal/workloads/endpoints"
)

var imageRef = regexp.MustCompile(`^[a-z0-9.-]+/[a-z0-9._/-]+(:[a-zA-Z0-9._-]+|@sha256:[a-f0-9]{64})$`)

func resources(domain, tenant, kind, name string, b []byte) ([]M, error) {
	if !label.MatchString(tenant) || !label.MatchString(name) {
		return nil, errors.New("invalid name")
	}
	ns := "tenant-" + tenant
	switch kind {
	case "deployments":
		var cfg deploymentFile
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
		local, err := registryImage(domain, tenant, cfg.Image)
		if err != nil {
			return nil, err
		}
		if local {
			container["imagePullPolicy"] = "Always"
			pod["imagePullSecrets"] = []M{{"name": pullSecret}}
		}
		meta := M{"labels": labels}
		if err := cfg.endpoints(container, meta); err != nil {
			return nil, err
		}
		deployment := manifests.Object("apps/v1", "Deployment", ns, app, M{"replicas": *cfg.Replicas, "selector": M{"matchLabels": labels}, "template": M{"metadata": meta, "spec": pod}})
		service := manifests.Object("v1", "Service", ns, app, M{"selector": labels, "ports": []M{{"name": "http", "port": 80, "targetPort": cfg.Port}}})
		return []M{deployment, service}, nil
	case "network":
		return network(domain, tenant, name, b)
	case "publications":
		return route(domain, tenant, name, b)
	case "resources":
		var cfg struct {
			Size      int `yaml:"storageGi"`
			Resources tenants.Resources
		}
		if config.Decode(b, &cfg) != nil || cfg.Size < 1 || cfg.Size > 10 {
			return nil, errors.New("storageGi must be 1..10")
		}
		db, err := (database{Size: cfg.Size, Resources: cfg.Resources}).cluster(tenant, name)
		if err != nil {
			return nil, err
		}
		return []M{db}, nil
	}
	return nil, errors.New("unknown resource type")
}

// The bootstrap-managed Argo application determines both tenant and type.
// Repository files are data only. Never run repository scripts or templates.
func generateWorkloads(app string) error {
	for kind, folder := range map[string]string{"deployments": "apps", "publications": "routes", "resources": "resources", "network": "."} {
		prefix := "qlab-" + kind + "-"
		if !strings.HasPrefix(app, prefix) {
			continue
		}
		tenant := strings.TrimPrefix(app, prefix)
		if !label.MatchString(tenant) {
			return errors.New("invalid tenant")
		}

		var domain []byte
		if kind != "resources" {
			data, err := os.ReadFile("/seed/domain")
			if err != nil {
				return err
			}
			domain = data
		}
		root, err := os.OpenRoot(".")
		if err != nil {
			return err
		}
		defer root.Close()
		var all []M
		var files []os.DirEntry
		if kind == "resources" {
			all, err = tenantResources(root, tenant)
		} else {
			files, err = listFiles(root, folder)
		}
		if err != nil {
			return err
		}
		for _, f := range files {
			if kind == "network" && (f.Name() == "README.md" || f.Name() == ".git") {
				continue
			}
			if !f.Type().IsRegular() || !strings.HasSuffix(f.Name(), ".yaml") {
				return fmt.Errorf("invalid input %s", f.Name())
			}
			b, err := root.ReadFile(filepath.Join(folder, f.Name()))
			if err != nil {
				return err
			}
			items, err := resources(string(domain), tenant, kind, strings.TrimSuffix(f.Name(), ".yaml"), b)
			if err != nil {
				return fmt.Errorf("%s: %w", f.Name(), err)
			}
			if kind == "deployments" {
				if err = injectEnv(root, strings.TrimSuffix(f.Name(), ".yaml"), items[0]); err != nil {
					return fmt.Errorf("%s: %w", f.Name(), err)
				}
			}
			all = append(all, items...)
		}
		for _, o := range all {
			if err = json.NewEncoder(os.Stdout).Encode(o); err != nil {
				return err
			}
			fmt.Println("---")
		}
		return nil
	}
	return errors.New("unknown app")
}

var label = endpoints.Name
