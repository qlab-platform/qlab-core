package gitops

import (
	"github.com/qlab-platform/qlab-core/internal/workloads/publication"

	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/qlab-platform/qlab-core/internal/config"
	"github.com/qlab-platform/qlab-core/internal/environments"
	"github.com/qlab-platform/qlab-core/internal/networking"
	"github.com/qlab-platform/qlab-core/internal/tenants"
	"github.com/qlab-platform/qlab-core/internal/workloads"
	"github.com/qlab-platform/qlab-core/internal/workloads/endpoints"
)

func resources(domain, tenant, kind, name string, b []byte) ([]M, error) {
	if !label.MatchString(tenant) || !label.MatchString(name) {
		return nil, errors.New("invalid name")
	}

	switch kind {
	case "deployments":
		return workloads.RenderDeployment(domain, tenant, name, b)
	case "network":
		return networking.Render(domain, tenant, name, b)
	case "publications":
		return publication.Render(domain, tenant, name, b)
	case "resources":
		var cfg struct {
			Size      int `yaml:"storageGi"`
			Resources tenants.Resources
		}
		if config.Decode(b, &cfg) != nil || cfg.Size < 1 || cfg.Size > 10 {
			return nil, errors.New("storageGi must be 1..10")
		}
		db, err := (workloads.Database{Size: cfg.Size, Resources: cfg.Resources}).Cluster(tenant, name)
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
				if err = environments.Inject(root, strings.TrimSuffix(f.Name(), ".yaml"), items[0]); err != nil {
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
