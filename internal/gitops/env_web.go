package gitops

import (
	"crypto/rand"
	"crypto/tls"

	"github.com/qlab-platform/qlab-core/internal/config"
	"github.com/qlab-platform/qlab-core/internal/environments"
	"github.com/qlab-platform/qlab-core/internal/identity"
	"github.com/qlab-platform/qlab-core/internal/workloads"

	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

//go:embed env.html
var envHTML []byte

type envServer struct {
	api
	tenants    []string
	host, auth string
}
type edit struct {
	Tenant, App, Revision, Mode, Action, Deployment string
	Variables, Secrets                              environments.Variables
	PR                                              int
	Base                                            string
}

func (s envServer) login(w http.ResponseWriter, r *http.Request) string {
	req, _ := http.NewRequestWithContext(r.Context(), "GET", s.auth, nil)
	req.Header.Set("Cookie", r.Header.Get("Cookie"))
	req.Header.Set("X-Forwarded-Host", s.host)
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-Uri", "/")
	req.Header.Set("X-Forwarded-Method", "GET")
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	req.Header.Set("X-Forwarded-For", ip)
	req.Header.Set("Accept", "text/html")
	client := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		http.Error(w, "SSO unavailable", 503)
		return ""
	}
	defer res.Body.Close()
	user := res.Header.Get("Remote-User")
	if res.StatusCode == 200 && identity.Login.MatchString(user) {
		return user
	}
	if r.Method == "GET" && res.StatusCode >= 300 && res.StatusCode < 400 {
		location := res.Header.Get("Location")
		if strings.HasPrefix(location, "https://auth."+strings.TrimPrefix(s.url, "https://git.")+"/") {
			http.Redirect(w, r, location, 302)
			return ""
		}
	}
	http.Error(w, "Sign in again", 401)
	return ""
}

func (s envServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	if r.Method == "GET" && r.URL.Path == "/healthz" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Host != s.host {
		http.Error(w, "Invalid host", 403)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/ui.js" {
		w.Header().Set("Content-Type", "text/javascript")
		w.Write(envJS)
		return
	}
	if r.Method == "POST" && (r.Header.Get("Origin") != "https://"+s.host || r.Header.Get("Content-Type") != "application/json") {
		http.Error(w, "Invalid origin", 403)
		return
	}
	user := s.login(w, r)
	if user == "" {
		return
	}
	if r.Method == "GET" && r.URL.Path == "/" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(envHTML)
		return
	}
	if r.Method != "POST" || r.URL.Path != "/api" {
		http.NotFound(w, r)
		return
	}
	var in edit
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil {
		http.Error(w, "Invalid request", 400)
		return
	}
	result, err := s.handle(user, in)
	if err != nil {
		if errors.Is(err, errDenied) {
			http.Error(w, "Нет доступа к этому разделу", 403)
			return
		}
		if errors.Is(err, errConflict) {
			http.Error(w, "PR или main изменился. Обновите страницу и проверьте изменения заново.", 409)
			return
		}
		if errors.Is(err, errInvalid) {
			http.Error(w, err.Error(), 422)
			return
		}
		fmt.Fprintln(os.Stderr, "env request", in.Action, err)
		http.Error(w, "Ошибка Git или SOPS. Проверьте конфигурацию.", 502)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

//go:embed env.js
var envJS []byte
var errDenied = errors.New("access denied")
var errConflict = errors.New("stale revision")
var errInvalid = errors.New("Проверьте данные")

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
		return M{"user": user, "access": access, "git": s.url}, nil
	}
	if !slices.Contains(s.tenants, in.Tenant) || (in.Mode != "envs" && in.Mode != "deployments") || s.authorize(in.Tenant, in.Mode, user) != nil {
		return nil, errDenied
	}
	rev, files, err := s.snapshot(in.Tenant)
	if err != nil {
		return nil, err
	}
	path := "/repos/" + in.Tenant + "/deployments"
	if in.Action == "status" && in.PR > 0 {
		var pr pull
		if err = s.call("GET", path+"/pulls/"+strconv.Itoa(in.PR), nil, &pr); err != nil {
			return nil, err
		}
		return M{"merged": pr.Merged, "state": pr.State}, nil
	}
	if in.Action == "pulls" {
		var prs []pull
		if err = s.call("GET", path+"/pulls?state=open&limit=50", nil, &prs); err != nil {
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
		return nil, errInvalid
	}
	file := "apps/" + in.App + ".yaml"
	out := M{"rev": rev}
	if in.Action == "save" && rev != in.Revision {
		return nil, errConflict
	}
	if in.Action == "approve" && in.PR <= 0 {
		return nil, errInvalid
	}
	if (in.Action == "read" || in.Action == "approve") && in.PR > 0 {
		var pr pull
		if err = s.call("GET", path+"/pulls/"+strconv.Itoa(in.PR), nil, &pr); err != nil {
			return nil, err
		}
		if pr.Number != in.PR || pr.State != "open" || pr.Draft || pr.Base.SHA != rev || in.Base != rev || pr.Head.Repo.ID == 0 || pr.Head.Repo.ID != pr.Base.Repo.ID || pr.Base.Ref != "main" || pr.MergeBase != rev {
			return nil, errConflict
		}
		before := files
		files, err = s.tree(path, pr.Head.SHA)
		if err != nil {
			return nil, err
		}
		out["rev"] = pr.Head.SHA
		scoped := visibleChange(in, before, files)
		out["canApprove"] = scoped
		if in.Action == "approve" {
			if !scoped {
				return nil, errDenied
			}
			if pr.Head.SHA != in.Revision {
				return nil, errConflict
			}
			roles, e := s.deploymentRoles(in.Tenant, before, files)
			if e != nil {
				return nil, errInvalid
			}
			if e = s.validateChanges(in.Tenant, "deployments", path, before, files); e != nil {
				return nil, errInvalid
			}
			body := s.approvalBody(in.Tenant, pr, user)
			endpoint := fmt.Sprintf("%s/issues/%d/comments", path, pr.Number)
			if e = s.call("POST", endpoint, M{"body": body}, nil); e != nil {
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
				b, e := s.blob(path, f)
				if e != nil {
					return nil, e
				}
				out["deployment"] = string(b)
			}
			return out, nil
		}
		if len(in.Deployment) > 65536 || s.allowed(in.Tenant, "deployments", in.App, nil, []byte(in.Deployment)) != nil {
			return nil, fmt.Errorf("%w: image, port, replicas, resources", errInvalid)
		}
		add(file, []byte(in.Deployment))
	} else {
		v, sec, e := s.envFiles(in.Tenant, in.App, files)
		if e != nil {
			return nil, e
		}
		if in.Action == "read" {
			b, e := s.blob(path, files[file])
			if e != nil {
				return nil, e
			}
			var cfg workloads.Deployment
			if config.Decode(b, &cfg) != nil {
				return nil, errInvalid
			}
			out["port"] = cfg.Port
			out["variables"] = v
			out["secrets"] = sec
			return out, nil
		}
		if in.Variables == nil || in.Secrets == nil || in.Variables.Check() != nil || in.Secrets.Check() != nil {
			return nil, fmt.Errorf("%w: недопустимое имя или значение", errInvalid)
		}
		for key := range in.Variables {
			if _, ok := in.Secrets[key]; ok {
				return nil, errInvalid
			}
			if _, ok := sec[key]; ok {
				return nil, fmt.Errorf("%w: секрет нельзя публиковать как обычную переменную", errInvalid)
			}
		}
		if !maps.Equal(v, in.Variables) {
			var b []byte
			if len(in.Variables) > 0 {
				b, e = yaml.Marshal(in.Variables)
				if e != nil || len(b) > 65536 {
					return nil, errInvalid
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
		return nil, fmt.Errorf("%w: нет изменений", errInvalid)
	}
	title := fmt.Sprintf("%s · %s · %s", in.Mode, in.App, user)
	return s.createPR(in.Tenant, rev, title, changes)
}

func (a api) createPR(tenant, rev, title string, changes []M) (M, error) {
	path := "/repos/" + tenant + "/deployments"
	branch := "qlab-" + strings.ToLower(rand.Text())
	if err := a.call("POST", path+"/branches", M{"old_ref_name": rev, "new_branch_name": branch}, nil); err != nil {
		return nil, err
	}
	if err := a.call("POST", path+"/contents", M{"branch": branch, "message": title, "files": changes}, nil); err != nil {
		return nil, err
	}
	var created struct{ Number int }
	if err := a.call("POST", path+"/pulls", M{"head": branch, "base": "main", "title": title}, &created); err != nil {
		return nil, err
	}
	return M{"number": created.Number, "url": fmt.Sprintf("%s/%s/deployments/pulls/%d", a.url, tenant, created.Number)}, nil
}

func ServeEnvs() error {
	a, tenants, err := watcherAPI("env-web")
	if err != nil {
		return err
	}
	d := os.Getenv("CREDENTIALS_DIRECTORY")
	handler := envServer{a, tenants, environments.EditorHost(a.url), "http://authelia.qlab-auth.svc.cluster.local:9091/api/authz/forward-auth"}
	srv := http.Server{Addr: ":8444", Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 30 * time.Second, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13}}
	return srv.ListenAndServeTLS(d+"/env.crt", d+"/env.key")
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
