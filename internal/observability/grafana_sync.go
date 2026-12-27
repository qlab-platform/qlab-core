package observability

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/qlab-platform/qlab-core/internal/clients/grafanaapi"
	"github.com/qlab-platform/qlab-core/internal/identity"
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

type DirectorySource struct {
	Global    func() (identity.Directory, error)
	ReadUsers func(string) ([]byte, error)
}

func Sync(a DirectorySource, tenants []string, heartbeat string) error {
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

func (g dashboardAPI) reconcile(a DirectorySource, tenants []string) error {
	if len(tenants) == 0 {
		return errors.New("no tenants")
	}
	directory, err := a.Global()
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
		local := identity.Grants{}
		if t != "qlab" {
			raw, e := a.ReadUsers(t + "/access")
			if e == nil {
				local, e = identity.ParseGrants(raw)
			}
			if e != nil {
				local = identity.Grants{}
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

func grafanaAccess(u grafUser, tenant string, d identity.Directory, local identity.Grants) (string, bool) {
	account, ok := d.Users[u.Login]
	if !ok || account.Disabled || u.IsDisabled || u.Login != "administrator" && !strings.EqualFold(account.Email, u.Email) {
		return "", false
	}
	if tenant == "qlab" {
		if d.Active(u.Login, "administrators") {
			return "Viewer", false
		}
		return "", false
	}
	if d.Active(u.Login, tenant) {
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

func (g dashboardAPI) syncMembers(t string, users []grafUser, d identity.Directory, local identity.Grants, logsOnly bool) error {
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

func (g dashboardAPI) syncOrg(t string, users []grafUser, d identity.Directory, local identity.Grants) error {
	if err := g.syncMembers(t, users, d, local, false); err != nil {
		return err
	}
	if err := g.ensureFolder("public", "Public"); err != nil {
		return err
	}
	if err := g.ensureMetrics(t); err != nil {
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
	for _, dash := range []M{GatewayDashboard(), SelfDashboard(), SecurityDashboard(), HostDashboard()} {
		if err := g.request("GET", "/dashboards/uid/"+dash["uid"].(string), nil, nil); err == grafanaapi.NotFound {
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
	if err == grafanaapi.NotFound {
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
	if err := g.request("GET", "/dashboards/uid/"+uid, nil, nil); err != grafanaapi.NotFound {
		return err
	}
	if err := g.request("POST", "/dashboards/db", M{"dashboard": Overview(t, private), "folderUid": folder, "overwrite": false}, nil); err != nil {
		return err
	}
	if private {
		return nil
	}
	return g.request("PATCH", "/org/preferences", M{"homeDashboardUID": uid}, nil)
}

func (g dashboardAPI) ensureLogs(t string) error {
	err := g.request("GET", "/datasources/uid/qlab-logs", nil, nil)
	if err == grafanaapi.NotFound {
		err = g.request("POST", "/datasources", LogSource(t), nil)
	}
	if err != nil {
		return err
	}
	err = g.request("GET", "/dashboards/uid/qlab-pod-logs", nil, nil)
	if err == grafanaapi.NotFound {
		return g.request("POST", "/dashboards/db", M{"dashboard": PodLogsDashboard, "overwrite": false}, nil)
	}
	return err
}

func (g dashboardAPI) request(method, path string, body, result any) error {
	err := (grafanaapi.Client{HTTP: g.client, Password: g.password, Org: g.org}).Request(method, path, body, result)

	return err
}

func (g dashboardAPI) ensureMetrics(t string) error {
	const path = "/datasources/uid/qlab-metrics"
	source := MetricsSource(t)
	var old struct {
		URL              string
		JSONData         struct{ HTTPHeaderName1 string }
		SecureJSONFields struct{ HTTPHeaderValue1 bool }
	}
	err := g.request("GET", path, nil, &old)
	if err == grafanaapi.NotFound {
		return g.request("POST", "/datasources", source, nil)
	}
	if err != nil {
		return err
	}
	if old.URL != source["url"] || t != "qlab" && (old.JSONData.HTTPHeaderName1 != TenantHeader || !old.SecureJSONFields.HTTPHeaderValue1) {
		return g.request("PUT", path, source, nil)
	}
	return nil
}
