package gitops

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/qlab-platform/qlab-core/internal/config"
	"github.com/qlab-platform/qlab-core/internal/environments"
	"github.com/qlab-platform/qlab-core/internal/environments/web"
	"github.com/qlab-platform/qlab-core/internal/workloads"
)

type envServer struct {
	reviewer
	tenants []string
}
type edit = web.Edit

func (s envServer) handle(user string, in edit) (M, error) {
	if in.Action == "list" {
		access := map[string][]string{}
		for _, tenant := range s.tenants {
			for _, role := range []string{"envs", "deployments"} {
				if s.authorize(tenant, role, user) == nil {
					access[tenant] = append(access[tenant], role)
				}
			}
		}
		return M{"user": user, "access": access, "git": s.URL}, nil
	}
	if !slices.Contains(s.tenants, in.Tenant) || (in.Mode != "envs" && in.Mode != "deployments") || s.authorize(in.Tenant, in.Mode, user) != nil {
		return nil, web.ErrDenied
	}
	rev, files, err := s.snapshot(in.Tenant)
	if err != nil {
		return nil, err
	}
	path := "/repos/" + in.Tenant + "/deployments"
	if in.Action == "status" && in.PR > 0 {
		var pr pull
		if err = s.Call("GET", path+"/pulls/"+strconv.Itoa(in.PR), nil, &pr); err != nil {
			return nil, err
		}
		return M{"merged": pr.Merged, "state": pr.State}, nil
	}
	if in.Action == "pulls" {
		var prs []pull
		if err = s.Call("GET", path+"/pulls?state=open&limit=50", nil, &prs); err != nil {
			return nil, err
		}
		list := []M{}
		for _, pr := range prs {
			if pr.Base.Ref == "main" && !pr.Draft {
				list = append(list, M{"number": pr.Number, "title": pr.Title})
			}
		}
		return M{"pulls": list}, nil
	}
	if in.Action == "apps" {
		apps := []string{}
		for key := range files {
			if strings.HasPrefix(key, "apps/") {
				apps = append(apps, strings.TrimSuffix(key[5:], ".yaml"))
			}
		}
		slices.Sort(apps)
		return M{"apps": apps, "rev": rev}, nil
	}
	if !label.MatchString(in.App) {
		return nil, web.ErrInvalid
	}
	file := "apps/" + in.App + ".yaml"
	out := M{"rev": rev}
	if in.Action == "save" && rev != in.Revision {
		return nil, web.ErrConflict
	}
	if in.Action == "approve" && in.PR <= 0 {
		return nil, web.ErrInvalid
	}
	if (in.Action == "read" || in.Action == "approve") && in.PR > 0 {
		var pr pull
		if err = s.Call("GET", path+"/pulls/"+strconv.Itoa(in.PR), nil, &pr); err != nil {
			return nil, err
		}
		if pr.Number != in.PR || pr.State != "open" || pr.Draft || pr.Base.SHA != rev || in.Base != rev || pr.Head.Repo.ID == 0 || pr.Head.Repo.ID != pr.Base.Repo.ID || pr.Base.Ref != "main" || pr.MergeBase != rev {
			return nil, web.ErrConflict
		}
		before := files
		files, err = s.Tree(path, pr.Head.SHA)
		if err != nil {
			return nil, err
		}
		out["rev"] = pr.Head.SHA
		scoped := visibleChange(in, before, files)
		out["canApprove"] = scoped
		if in.Action == "approve" {
			if !scoped {
				return nil, web.ErrDenied
			}
			if pr.Head.SHA != in.Revision {
				return nil, web.ErrConflict
			}
			roles, e := s.deploymentRoles(in.Tenant, before, files)
			if e != nil {
				return nil, web.ErrInvalid
			}
			if e = s.validateChanges(in.Tenant, "deployments", path, before, files); e != nil {
				return nil, web.ErrInvalid
			}
			body := s.approvalBody(in.Tenant, pr, user)
			endpoint := fmt.Sprintf("%s/issues/%d/comments", path, pr.Number)
			if e = s.Call("POST", endpoint, M{"body": body}, nil); e != nil {
				return nil, e
			}
			return M{"roles": roles}, nil
		}
	}
	var changes []M
	add := func(key string, data []byte) {
		f, ok := files[key]
		op := "create"
		if ok {
			op = "update"
		}
		if data == nil {
			if !ok {
				return
			}
			op = "delete"
		}
		changes = append(changes, M{"operation": op, "path": key, "sha": f.SHA, "content": base64.StdEncoding.EncodeToString(data)})
	}
	if in.Mode == "deployments" {
		if in.Action == "read" {
			if f, ok := files[file]; ok {
				b, e := s.Blob(path, f)
				if e != nil {
					return nil, e
				}
				out["deployment"] = string(b)
			}
			return out, nil
		}
		if len(in.Deployment) > 65536 || s.allowed(in.Tenant, "deployments", in.App, nil, []byte(in.Deployment)) != nil {
			return nil, fmt.Errorf("%w: image, port, replicas, resources", web.ErrInvalid)
		}
		add(file, []byte(in.Deployment))
	} else {
		v, sec, e := s.envFiles(in.Tenant, in.App, files)
		if e != nil {
			return nil, e
		}
		if in.Action == "read" {
			b, e := s.Blob(path, files[file])
			if e != nil {
				return nil, e
			}
			var cfg workloads.Deployment
			if config.Decode(b, &cfg) != nil {
				return nil, web.ErrInvalid
			}
			out["port"] = cfg.Port
			out["variables"] = v
			out["secrets"] = sec
			return out, nil
		}
		if in.Variables == nil || in.Secrets == nil || in.Variables.Check() != nil || in.Secrets.Check() != nil {
			return nil, fmt.Errorf("%w: недопустимое имя или значение", web.ErrInvalid)
		}
		for key := range in.Variables {
			if _, ok := in.Secrets[key]; ok {
				return nil, web.ErrInvalid
			}
			if _, ok := sec[key]; ok {
				return nil, fmt.Errorf("%w: секрет нельзя публиковать как обычную переменную", web.ErrInvalid)
			}
		}
		if !maps.Equal(v, in.Variables) {
			var b []byte
			if len(in.Variables) > 0 {
				b, e = yaml.Marshal(in.Variables)
				if e != nil || len(b) > 65536 {
					return nil, web.ErrInvalid
				}
			}
			add("envs/"+in.App+".yaml", b)
		}
		if !maps.Equal(sec, in.Secrets) {
			var b []byte
			if len(in.Secrets) > 0 {
				b, e = environments.Seal(in.Tenant, in.App, in.Secrets)
				if e != nil {
					return nil, e
				}
				check, e := environments.Unseal(in.Tenant, in.App, b)
				if e != nil || !maps.Equal(check, in.Secrets) {
					return nil, errors.New("SOPS roundtrip failed")
				}
			}
			add("secrets/"+in.App+".yaml", b)
		}
	}
	if in.Action != "save" || len(changes) == 0 {
		return nil, fmt.Errorf("%w: нет изменений", web.ErrInvalid)
	}
	title := fmt.Sprintf("%s · %s · %s", in.Mode, in.App, user)
	return s.createPR(in.Tenant, rev, title, changes)
}

func (a reviewer) createPR(tenant, rev, title string, changes []M) (M, error) {
	path := "/repos/" + tenant + "/deployments"
	branch := "qlab-" + strings.ToLower(rand.Text())
	if err := a.Call("POST", path+"/branches", M{"old_ref_name": rev, "new_branch_name": branch}, nil); err != nil {
		return nil, err
	}
	if err := a.Call("POST", path+"/contents", M{"branch": branch, "message": title, "files": changes}, nil); err != nil {
		return nil, err
	}
	var created struct{ Number int }
	if err := a.Call("POST", path+"/pulls", M{"head": branch, "base": "main", "title": title}, &created); err != nil {
		return nil, err
	}
	return M{"number": created.Number, "url": fmt.Sprintf("%s/%s/deployments/pulls/%d", a.URL, tenant, created.Number)}, nil
}

func ServeEnvs() error {
	a, tenants, err := watcherAPI("env-web")
	if err != nil {
		return err
	}
	d := os.Getenv("CREDENTIALS_DIRECTORY")
	handler := web.Server{GitURL: a.URL, Host: environments.EditorHost(a.URL), Auth: "http://authelia.qlab-auth.svc.cluster.local:9091/api/authz/forward-auth", Handle: envServer{a, tenants}.handle}
	return handler.Serve(d)
}

// The comparison dialog covers exactly one app and one editor.
func visibleChange(in edit, before, after tree) bool {
	allowed := func(k string) bool {
		name := in.App + ".yaml"
		switch in.Mode {
		case "envs":
			return k == "envs/"+name || k == "secrets/"+name
		case "deployments":
			return k == "apps/"+name
		}
		return false
	}
	changed := false
	for k, f := range before {
		if f.SHA != after[k].SHA {
			if !allowed(k) {
				return false
			}
			changed = true
		}
	}
	for k, f := range after {
		if f.SHA != before[k].SHA {
			if !allowed(k) {
				return false
			}
			changed = true
		}
	}
	return changed
}
