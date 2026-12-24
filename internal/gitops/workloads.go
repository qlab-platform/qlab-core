package gitops

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var label = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,30}[a-z0-9])?$`)
var imageRef = regexp.MustCompile(`^[a-z0-9.-]+/[a-z0-9._/-]+(:[a-zA-Z0-9._-]+|@sha256:[a-f0-9]{64})$`)

func object(api, kind, namespace, name string, spec M) M {
	return M{"apiVersion": api, "kind": kind, "metadata": M{"name": name, "namespace": namespace}, "spec": spec}
}

func resources(tenant, kind, name string, b []byte) ([]M, error) {
	if !label.MatchString(tenant) || !label.MatchString(name) {
		return nil, errors.New("invalid name")
	}
	ns := "tenant-" + tenant
	switch kind {
	case "deployments":
		var cfg struct {
			Image    string
			Port     int
			Replicas *int
		}
		if decode(b, &cfg) != nil || cfg.Replicas == nil || *cfg.Replicas < 0 || *cfg.Replicas > 3 || cfg.Port < 1 || cfg.Port > 65535 || !imageRef.MatchString(cfg.Image) {
			return nil, errors.New("expected registry/image:tag, port and replicas (0..3)")
		}
		app := "app-" + name
		labels := M{"app": app}
		sec := M{"allowPrivilegeEscalation": false, "capabilities": M{"drop": []string{"ALL"}}}
		container := M{"name": "app", "image": cfg.Image, "ports": []M{{"containerPort": cfg.Port}}, "securityContext": sec, "resources": M{"requests": M{"cpu": "20m", "memory": "32Mi"}, "limits": M{"cpu": "500m", "memory": "256Mi"}}}
		pod := M{"automountServiceAccountToken": false, "enableServiceLinks": false, "securityContext": M{"runAsNonRoot": true, "runAsUser": 101, "seccompProfile": M{"type": "RuntimeDefault"}}, "containers": []M{container}}
		deployment := object("apps/v1", "Deployment", ns, app, M{"replicas": *cfg.Replicas, "selector": M{"matchLabels": labels}, "template": M{"metadata": M{"labels": labels}, "spec": pod}})
		service := object("v1", "Service", ns, app, M{"selector": labels, "ports": []M{{"name": "http", "port": 80, "targetPort": cfg.Port}}})
		return []M{deployment, service}, nil
	case "publications":
		var cfg struct{ Application string }
		if decode(b, &cfg) != nil || !label.MatchString(cfg.Application) {
			return nil, errors.New("invalid application")
		}
		path := M{"path": "/", "pathType": "Prefix", "backend": M{"service": M{"name": "app-" + cfg.Application, "port": M{"number": 80}}}}
		rule := M{"host": name + "." + tenant + ".apps.test", "http": M{"paths": []M{path}}}
		ing := object("networking.k8s.io/v1", "Ingress", ns, "route-"+name, M{"ingressClassName": "traefik", "rules": []M{rule}})
		ing["metadata"].(M)["annotations"] = M{"traefik.ingress.kubernetes.io/router.entrypoints": "web"}
		return []M{ing}, nil
	case "resources":
		var cfg struct {
			Size int `yaml:"storageGi"`
		}
		if decode(b, &cfg) != nil || cfg.Size < 1 || cfg.Size > 10 {
			return nil, errors.New("storageGi must be 1..10")
		}
		db := object("postgresql.cnpg.io/v1", "Cluster", ns, "db-"+name, M{"instances": 1, "storage": M{"storageClass": "local-path", "size": fmt.Sprint(cfg.Size) + "Gi"}, "bootstrap": M{"initdb": M{"owner": "app", "database": "app"}}})
		return []M{db}, nil
	}
	return nil, errors.New("unknown resource type")
}

// The bootstrap-managed Argo application determines both tenant and type.
// Repository files are data only. Never run repository scripts or templates.
func generateWorkloads(app string) error {
	for kind, folder := range map[string]string{"deployments": "apps", "publications": "routes", "resources": "requests"} {
		prefix := "qlab-" + kind + "-"
		if !strings.HasPrefix(app, prefix) {
			continue
		}
		tenant := strings.TrimPrefix(app, prefix)
		if !label.MatchString(tenant) {
			return errors.New("invalid tenant")
		}
		if kind == "resources" {
			folder += "/" + tenant
		}
		root, err := os.OpenRoot(".")
		if err != nil {
			return err
		}
		defer root.Close()
		d, err := root.Open(folder)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		defer d.Close()
		files, err := d.ReadDir(-1)
		if err != nil {
			return err
		}
		var all []M
		for _, f := range files {
			if !f.Type().IsRegular() || !strings.HasSuffix(f.Name(), ".yaml") {
				return fmt.Errorf("invalid input %s", f.Name())
			}
			b, err := root.ReadFile(filepath.Join(folder, f.Name()))
			if err != nil {
				return err
			}
			items, err := resources(tenant, kind, strings.TrimSuffix(f.Name(), ".yaml"), b)
			if err != nil {
				return fmt.Errorf("%s: %w", f.Name(), err)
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
