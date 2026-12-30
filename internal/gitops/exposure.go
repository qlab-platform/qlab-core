package gitops

import (
	"errors"
	"strings"

	"github.com/qlab-platform/qlab-core/internal/config"
	"github.com/qlab-platform/qlab-core/internal/networking"
	"github.com/qlab-platform/qlab-core/internal/workloads/publication"
)

func (a reviewer) exposure(tenant, kind string, after tree) error {
	var public []string
	var rules []networking.Rules
	for _, k := range []string{"network", "publications"} {
		path := "/repos/" + tenant + "/" + k
		files := after
		if k != kind {
			var branch struct{ Commit struct{ ID string } }
			if err := a.Call("GET", path+"/branches/main", nil, &branch); err != nil {
				return err
			}
			var err error
			files, err = a.Tree(path, branch.Commit.ID)
			if err != nil {
				return err
			}
		}
		for key, f := range files {
			if f.SHA == "" || !strings.HasSuffix(key, ".yaml") {
				continue
			}
			b, err := a.Blob(path, f)
			if err != nil {
				return err
			}
			if k == "network" {
				var cfg networking.Rules
				if config.Decode(b, &cfg) != nil {
					return errors.New("invalid policy")
				}
				rules = append(rules, cfg)
			} else if strings.HasPrefix(key, "routes/") {
				var p publication.Publication
				if config.Decode(b, &p) != nil {
					return errors.New("invalid publication")
				}
				if p.Visibility == "public" {
					public = append(public, p.Application)
				}
			}
		}
	}
	return networking.CheckExposure(public, rules)
}
