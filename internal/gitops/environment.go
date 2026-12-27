package gitops

import (
	"errors"

	"github.com/qlab-platform/qlab-core/internal/environments"
)

func (a api) snapshot(tenant string) (string, tree, error) {
	path := "/repos/" + tenant + "/deployments"
	var branch struct{ Commit struct{ ID string } }
	if err := a.call("GET", path+"/branches/main", nil, &branch); err != nil {
		return "", nil, err
	}
	files, err := a.tree(path, branch.Commit.ID)
	return branch.Commit.ID, files, err
}
func (a api) envFiles(tenant, app string, files tree) (environments.Variables, environments.Variables, error) {
	if !label.MatchString(app) || files["apps/"+app+".yaml"].SHA == "" {
		return nil, nil, errors.New("unknown app")
	}
	load := func(folder string) ([]byte, error) {
		f, ok := files[folder+"/"+app+".yaml"]
		if !ok {
			return nil, nil
		}
		return a.blob("/repos/"+tenant+"/deployments", f)
	}
	raw, err := load("envs")
	if err != nil {
		return nil, nil, err
	}
	v, err := environments.Parse(raw)
	if err != nil {
		return nil, nil, err
	}
	raw, err = load("secrets")
	if err != nil {
		return nil, nil, err
	}
	s, err := environments.Unseal(tenant, app, raw)
	if err != nil {
		return nil, nil, err
	}
	for k := range s {
		if _, ok := v[k]; ok {
			return nil, nil, errors.New("duplicate variable and secret")
		}
	}
	return v, s, nil
}
