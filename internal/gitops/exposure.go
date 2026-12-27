package gitops

import (
	"errors"
	"fmt"
	"strings"

	"github.com/qlab-platform/qlab-core/internal/config"
)

// Treat every granted ingress as usable. A sender can enable its egress at
// any time. Check both PR types so publishing an existing client also requires
// the recipient's opt-in. Track indirect paths through intermediate apps.
func checkExposure(public []string, rules []networkFile) error {
	type edge struct {
		target  string
		allowed bool
	}
	links := map[string][]edge{}
	for _, cfg := range rules {
		for _, r := range cfg.Ingress {
			for _, src := range r.From.Applications {
				links[src] = append(links[src], edge{cfg.Application, r.From.AllowPublic})
			}
		}
	}
	seen := map[string]bool{}
	for len(public) > 0 {
		src := public[0]
		public = public[1:]
		if seen[src] {
			continue
		}
		seen[src] = true
		for _, e := range links[src] {
			if !e.allowed {
				return fmt.Errorf("public path %s to %s requires allowPublic on receiver", src, e.target)
			}
			public = append(public, e.target)
		}
	}
	return nil
}

func (a api) exposure(tenant, kind string, after tree) error {
	var public []string
	var rules []networkFile
	for _, k := range []string{"network", "publications"} {
		path := "/repos/" + tenant + "/" + k
		files := after
		if k != kind {
			var branch struct{ Commit struct{ ID string } }
			if err := a.call("GET", path+"/branches/main", nil, &branch); err != nil {
				return err
			}
			var err error
			files, err = a.tree(path, branch.Commit.ID)
			if err != nil {
				return err
			}
		}
		for key, f := range files {
			if f.SHA == "" || !strings.HasSuffix(key, ".yaml") {
				continue
			}
			b, err := a.blob(path, f)
			if err != nil {
				return err
			}
			if k == "network" {
				var cfg networkFile
				if config.Decode(b, &cfg) != nil {
					return errors.New("invalid policy")
				}
				rules = append(rules, cfg)
			} else if strings.HasPrefix(key, "routes/") {
				var p publication
				if config.Decode(b, &p) != nil {
					return errors.New("invalid publication")
				}
				if p.Visibility == "public" {
					public = append(public, p.Application)
				}
			}
		}
	}
	return checkExposure(public, rules)
}
