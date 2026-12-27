package gitops

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Grafana's administrative API is called over loopback by the sync sidecar.
// Only the local service account is a server administrator.
type dashboardAPI struct {
	client   *http.Client
	password string
	org      int
}
type grafUser struct {
	ID, UserID         int
	Login, Email, Role string
	IsDisabled         bool
}
type grafOrg struct {
	ID   int
	Name string
}

func (g dashboardAPI) request(method, path string, body, result any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(method, "http://127.0.0.1:3000/api"+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.SetBasicAuth("qlab-local-root", g.password)
	req.Header.Set("Content-Type", "application/json")
	if g.org > 0 {
		req.Header.Set("X-Grafana-Org-Id", strconv.Itoa(g.org))
	}
	res, err := g.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == 404 {
		return notFound
	}
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("Grafana %s %s: %s", method, path, res.Status)
	}
	if result != nil {
		return json.NewDecoder(res.Body).Decode(result)
	}
	return nil
}

func GrafanaSync() error {
	a, tenants, err := watcherAPI("reader")
	if err != nil {
		return err
	}
	pass, err := os.ReadFile(os.Getenv("CREDENTIALS_DIRECTORY") + "/password")
	if err != nil {
		return err
	}
	g := dashboardAPI{client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, password: string(pass)}
	initialized := false
	for {
		if err := g.reconcile(a, tenants); err != nil {
			fmt.Fprintln(os.Stderr, err)
		} else if err := os.WriteFile(heartbeat, []byte("ready"), 0600); err != nil {
			return err
		} else if !initialized {
			fmt.Println("Grafana synchronized", tenants, "and qlab")
			initialized = true
		}
		time.Sleep(15 * time.Second)
	}
}

func (g dashboardAPI) reconcile(a api, tenants []string) error {
	if len(tenants) == 0 {
		return errors.New("no tenants")
	}
	directory, err := a.globalUsers()
	if err != nil {
		return err
	}
	var orgs []grafOrg
	if err = g.request("GET", "/orgs?perpage=1000", nil, &orgs); err != nil {
		return err
	}
	ids := map[string]int{}
	for _, o := range orgs {
		if o.ID == 1 && o.Name == "Main Org." {
			o.Name = tenants[0]
			if err = g.request("PUT", "/orgs/1", M{"name": o.Name}, nil); err != nil {
				return err
			}
		}
		ids[o.Name] = o.ID
	}
	if ids["qlab"] == 1 {
		return errors.New("default Grafana organization cannot be private")
	}
	var users []grafUser
	for page := 1; ; page++ {
		var batch []grafUser
		if err = g.request("GET", fmt.Sprintf("/users?perpage=100&page=%d", page), nil, &batch); err != nil {
			return err
		}
		users = append(users, batch...)
		if len(batch) < 100 {
			break
		}
	}
	var failures []error
	for _, t := range append([]string{"qlab"}, tenants...) {
		ensureOrg := func(name string) (dashboardAPI, error) {
			if ids[name] == 0 {
				var out struct{ OrgID int }
				if err := g.request("POST", "/orgs", M{"name": name}, &out); err != nil {
					return g, err
				}
				ids[name] = out.OrgID
			}
			if ids[name] <= 0 || (strings.HasPrefix(name, "logs:") && ids[name] == 1) {
				return g, errors.New("invalid organization ID")
			}
			scoped := g
			scoped.org = ids[name]
			return scoped, nil
		}
		local := grants{}
		if t != "qlab" {
			raw, e := a.mainUsers(t + "/access")
			if e == nil {
				local, e = parseGrants(raw)
			}
			if e != nil {
				local = grants{}
				failures = append(failures, fmt.Errorf("%s/access unavailable: %w", t, e))
			}
		}
		if t != "qlab" {
			logs, e := ensureOrg("logs:" + t)
			if e == nil {
				e = logs.syncMembers(t, users, directory, local, true)
			}
			if e == nil {
				e = logs.ensureLogs(t)
			}
			if e != nil {
				failures = append(failures, fmt.Errorf("logs %s: %w", t, e))
			}
		}
		scoped, e := ensureOrg(t)
		if e != nil {
			return e
		}
		if err = scoped.syncOrg(t, users, directory, local); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", t, err))
		}
	}
	return errors.Join(failures...)
}

func grafanaAccess(u grafUser, tenant string, d Directory, local grants) (string, bool) {
	account, ok := d.Users[u.Login]
	if !ok || account.Disabled || u.IsDisabled || u.Login != "administrator" && !strings.EqualFold(account.Email, u.Email) {
		return "", false
	}
	if tenant == "qlab" {
		if d.active(u.Login, "administrators") {
			return "Viewer", false
		}
		return "", false
	}
	if d.active(u.Login, tenant) {
		roles := local.Users[u.Login].Roles
		if slices.Contains(roles, "grafana-admin") {
			return "Editor", true
		}
		if slices.Contains(roles, "grafana-read") {
			return "Viewer", true
		}
	}
	return "Viewer", false
}

func (g dashboardAPI) syncMembers(t string, users []grafUser, d Directory, local grants, logsOnly bool) error {
	path := fmt.Sprintf("/orgs/%d/users", g.org)
	var members []grafUser
	if err := g.request("GET", path, nil, &members); err != nil {
		return err
	}
	existing := map[int]string{}
	for _, m := range members {
		existing[m.UserID] = m.Role
	}
	readers := map[int]bool{}
	for _, u := range users {
		if u.ID == 1 {
			continue
		}
		role, private := grafanaAccess(u, t, d, local)
		if logsOnly && !private {
			role = ""
		}
		old := existing[u.ID]
		if role != old {
			url := path + "/" + strconv.Itoa(u.ID)
			var err error
			switch {
			case role == "":
				err = g.request("DELETE", url, nil, nil)
			case old == "":
				err = g.request("POST", path, M{"loginOrEmail": u.Login, "role": role}, nil)
			default:
				err = g.request("PATCH", url, M{"role": role}, nil)
			}
			if err != nil {
				return err
			}
		}
		if private {
			readers[u.ID] = true
		}
	}
	if t != "qlab" && !logsOnly {
		if err := g.privateFolder(readers); err != nil {
			return err
		}
	}
	return nil
}

func (g dashboardAPI) syncOrg(t string, users []grafUser, d Directory, local grants) error {
	if err := g.syncMembers(t, users, d, local, false); err != nil {
		return err
	}
	if err := g.ensureFolder("public", "Public"); err != nil {
		return err
	}
	source := M{"uid": "qlab-metrics", "type": "prometheus", "access": "proxy", "name": "Prometheus", "url": "http://prom-" + t + ":9090", "isDefault": true, "jsonData": M{"timeInterval": "30s", "httpMethod": "POST"}}
	if err := g.request("GET", "/datasources/uid/qlab-metrics", nil, nil); err == notFound {
		if err = g.request("POST", "/datasources", source, nil); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if t == "qlab" {
		if err := g.ensureLogs(t); err != nil {
			return err
		}
	}
	if err := g.ensureDashboard(t, false); err != nil {
		return err
	}
	if t != "qlab" {
		return g.ensureDashboard(t, true)
	}
	for _, dash := range []M{gatewayDashboard(), selfDashboard(), securityDashboard(), hostDashboard()} {
		if err := g.request("GET", "/dashboards/uid/"+dash["uid"].(string), nil, nil); err == notFound {
			if err = g.request("POST", "/dashboards/db", M{"dashboard": dash, "folderUid": "public", "overwrite": false}, nil); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	return nil
}
func (g dashboardAPI) ensureFolder(uid, title string) error {
	err := g.request("GET", "/folders/"+uid, nil, nil)
	if err == notFound {
		return g.request("POST", "/folders", M{"uid": uid, "title": title}, nil)
	}
	return err
}
func (g dashboardAPI) privateFolder(readers map[int]bool) error {
	var list struct {
		Teams []struct {
			ID   int
			Name string
		}
	}
	if err := g.request("GET", "/teams/search?name=grafana-read", nil, &list); err != nil {
		return err
	}
	id := 0
	for _, t := range list.Teams {
		if t.Name == "grafana-read" {
			id = t.ID
		}
	}
	if id == 0 {
		var team struct{ TeamID int }
		if err := g.request("POST", "/teams", M{"name": "grafana-read"}, &team); err != nil {
			return err
		}
		id = team.TeamID
	}
	if id == 0 {
		return errors.New("missing private team")
	}
	path := fmt.Sprintf("/teams/%d/members", id)
	var members []grafUser
	if err := g.request("GET", path, nil, &members); err != nil {
		return err
	}
	for _, u := range members {
		if !readers[u.UserID] {
			if err := g.request("DELETE", path+"/"+strconv.Itoa(u.UserID), nil, nil); err != nil {
				return err
			}
		}
		delete(readers, u.UserID)
	}
	for uid := range readers {
		if err := g.request("POST", path, M{"userId": uid}, nil); err != nil {
			return err
		}
	}
	if err := g.ensureFolder("private", "Private"); err != nil {
		return err
	}
	var perms []struct {
		Role               string
		TeamID, Permission int
	}
	if err := g.request("GET", "/folders/private/permissions", nil, &perms); err != nil {
		return err
	}
	valid := 0
	for _, p := range perms {
		switch {
		case p.Role == "Admin":
			continue
		case p.Role == "Editor" && p.Permission == 2:
			valid |= 1
		case p.TeamID == id && p.Permission == 1:
			valid |= 2
		default:
			valid |= 4
		}
	}
	if valid == 3 {
		return nil
	}
	return g.request("POST", "/folders/private/permissions", M{"items": []M{{"teamId": id, "permission": 1}, {"role": "Editor", "permission": 2}, {"role": "Admin", "permission": 4}}}, nil)
}
func (g dashboardAPI) ensureDashboard(t string, private bool) error {
	uid, folder := "kubernetes", "public"
	if private {
		uid, folder = "workloads", "private"
	}
	if err := g.request("GET", "/dashboards/uid/"+uid, nil, nil); err != notFound {
		return err
	}
	if err := g.request("POST", "/dashboards/db", M{"dashboard": overview(t, private), "folderUid": folder, "overwrite": false}, nil); err != nil {
		return err
	}
	if private {
		return nil
	}
	return g.request("PATCH", "/org/preferences", M{"homeDashboardUID": uid}, nil)
}

func (g dashboardAPI) ensureLogs(t string) error {
	err := g.request("GET", "/datasources/uid/qlab-logs", nil, nil)
	if err == notFound {
		return g.request("POST", "/datasources", logSource(t), nil)
	}
	return err
}
