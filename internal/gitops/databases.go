package gitops

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/qlab-platform/qlab-core/internal/config"
	"github.com/qlab-platform/qlab-core/internal/manifests"
	"github.com/qlab-platform/qlab-core/internal/tenants"
)

type database struct {
	Size      int               `yaml:"storageGi"`
	Resources tenants.Resources `yaml:",inline"`
}

func (cfg database) cluster(tenant, name string) (M, error) {
	if !label.MatchString(tenant) || !label.MatchString(name) {
		return nil, errors.New("invalid tenant or database name")
	}
	if cfg.Size < 1 || cfg.Size > 10 {
		return nil, errors.New("storageGi must be 1..10")
	}
	res, err := cfg.Resources.Manifest(true)
	if err != nil {
		return nil, err
	}
	return manifests.Object("postgresql.cnpg.io/v1", "Cluster", "tenant-"+tenant, "db-"+name, M{
		"instances": 1, "resources": res,
		"storage":   M{"storageClass": "local-path", "size": fmt.Sprint(cfg.Size) + "Gi"},
		"bootstrap": M{"initdb": M{"owner": "app", "database": "app"}},
	}), nil
}

func databaseList(tenant string, raw []byte) ([]M, error) {
	var cfg struct{ Databases []map[string]database }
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
			cluster, err := db.cluster(tenant, name)
			if err != nil {
				return nil, fmt.Errorf("database %s: %w", name, err)
			}
			out = append(out, cluster)
		}
	}
	return out, nil
}

func optionalFile(root *os.Root, path string, max int64) ([]byte, error) {
	info, err := root.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > max {
		return nil, fmt.Errorf("invalid %s", path)
	}
	return root.ReadFile(path)
}

func tenantResources(root *os.Root, tenant string) ([]M, error) {
	if !label.MatchString(tenant) {
		return nil, errors.New("invalid tenant")
	}
	dir := "resources/" + tenant
	entries, err := listFiles(root, dir)
	if err != nil {
		return nil, err
	}
	for _, f := range entries {
		if f.Name() != "budgets.yaml" && f.Name() != "databases.yaml" {
			return nil, fmt.Errorf("unexpected file %s/%s", dir, f.Name())
		}
	}
	q, err := readBudget(root, tenant)
	if err != nil {
		return nil, fmt.Errorf("%s/budgets.yaml: %w", dir, err)
	}
	out := []M{q}
	raw, err := optionalFile(root, dir+"/databases.yaml", 65536)
	if err != nil {
		return nil, err
	}
	// A tenant may migrate independently. Never silently shadow an older database.
	legacy := "requests/" + tenant
	files, err := listFiles(root, legacy)
	if err != nil {
		return nil, err
	}
	if raw != nil {
		if len(files) > 0 {
			return nil, fmt.Errorf("remove %s files in the same commit as databases.yaml", legacy)
		}
		items, err := databaseList(tenant, raw)
		if err != nil {
			return nil, fmt.Errorf("%s/databases.yaml: %w", dir, err)
		}
		return append(out, items...), nil
	}
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".yaml") {
			return nil, fmt.Errorf("invalid request %s", f.Name())
		}
		data, err := optionalFile(root, filepath.Join(legacy, f.Name()), 65536)
		if err != nil {
			return nil, err
		}
		items, err := resources("", tenant, "resources", strings.TrimSuffix(f.Name(), ".yaml"), data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name(), err)
		}
		out = append(out, items...)
	}
	return out, nil
}

func listFiles(root *os.Root, dir string) ([]os.DirEntry, error) {
	info, err := root.Lstat(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("expected directory %s", dir)
	}
	f, err := root.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}
