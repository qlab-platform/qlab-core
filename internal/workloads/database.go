package workloads

import (
	"errors"
	"fmt"

	"github.com/qlab-platform/qlab-core/internal/config"
	"github.com/qlab-platform/qlab-core/internal/manifests"
	"github.com/qlab-platform/qlab-core/internal/tenants"
	"github.com/qlab-platform/qlab-core/internal/workloads/endpoints"
)

type Database struct {
	Size      int               `yaml:"storageGi"`
	Resources tenants.Resources `yaml:",inline"`
}

func (cfg Database) Cluster(tenant, name string) (M, error) {
	if !endpoints.Name.MatchString(tenant) || !endpoints.Name.MatchString(name) {
		return nil, errors.New("invalid tenant or database name")
	}
	if cfg.Size < 1 || cfg.Size > 10 {
		return nil, errors.New("storageGi must be 1..10")
	}
	res, err := cfg.Resources.DatabaseManifest()
	if err != nil {
		return nil, err
	}
	return manifests.Object("postgresql.cnpg.io/v1", "Cluster", "tenant-"+tenant, "db-"+name, M{
		"instances": 1, "resources": res,
		"storage":   M{"storageClass": "local-path", "size": fmt.Sprint(cfg.Size) + "Gi"},
		"bootstrap": M{"initdb": M{"owner": "app", "database": "app"}},
	}), nil
}

func DatabaseList(tenant string, raw []byte) ([]M, error) {
	var cfg struct{ Databases []map[string]Database }
	if config.Decode(raw, &cfg) != nil || cfg.Databases == nil {
		return nil, errors.New("expected databases list with storageGi, requests and limits under each name")
	}
	if len(cfg.Databases) > 3 {
		return nil, errors.New("at most 3 databases per tenant")
	}
	seen := map[string]bool{}
	var out []M
	for i, item := range cfg.Databases {
		if len(item) != 1 {
			return nil, fmt.Errorf("databases[%d]: expected one database name", i)
		}
		for name, db := range item {
			if seen[name] {
				return nil, fmt.Errorf("duplicate database %q", name)
			}
			seen[name] = true
			cluster, err := db.Cluster(tenant, name)
			if err != nil {
				return nil, fmt.Errorf("database %s: %w", name, err)
			}
			out = append(out, cluster)
		}
	}
	return out, nil
}
