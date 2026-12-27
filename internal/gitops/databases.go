package gitops

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/qlab-platform/qlab-core/internal/workloads"
)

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
		items, err := workloads.DatabaseList(tenant, raw)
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
