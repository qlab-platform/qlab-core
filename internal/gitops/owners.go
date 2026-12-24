package gitops

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
)

type owners struct{ Users []string }
type deploymentFile struct {
	Image     string
	Port      int
	Replicas  *int
	Owners    owners
	Resources workloadResources
}

func (d deploymentFile) validOwners() bool {
	for _, u := range d.Owners.Users {
		if !login.MatchString(u) || u == bot || strings.Contains(u, "..") {
			return false
		}
	}
	return true
}
func (d deploymentFile) owns(user string) bool {
	if len(d.Owners.Users) == 0 {
		return user == "administrator"
	}
	return slices.Contains(d.Owners.Users, user)
}

type revision struct {
	SHA, Ref string
	Repo     struct{ ID int64 }
}
type pull struct {
	Number     int
	Head, Base revision
	Draft      bool
	MergeBase  string `json:"merge_base"`
}
type entry struct {
	Path, Mode, Type, SHA string
	Size                  int
}
type tree map[string]entry

var shaPattern = regexp.MustCompile("^[0-9a-f]{40}$")

func (a api) tree(path, sha string) (tree, error) {
	var res struct {
		Tree      []entry
		Truncated bool
		Total     int `json:"total_count"`
	}
	if !shaPattern.MatchString(sha) {
		return nil, errors.New("invalid revision")
	}
	if err := a.call("GET", path+"/git/trees/"+sha+"?recursive=true", nil, &res); err != nil {
		return nil, err
	}
	if res.Truncated || len(res.Tree) != res.Total {
		return nil, errors.New("incomplete tree")
	}
	files := tree{}
	for _, f := range res.Tree {
		if f.Type == "tree" {
			continue
		}
		if f.Mode != "100644" || f.Type != "blob" || f.Size > 65536 || !shaPattern.MatchString(f.SHA) {
			return nil, errors.New("unsupported file")
		}
		if _, found := files[f.Path]; found {
			return nil, errors.New("duplicate path")
		}
		files[f.Path] = f
	}
	return files, nil
}
func (a api) blob(path string, f entry) ([]byte, error) {
	var v struct{ Content string }
	if err := a.call("GET", path+"/git/blobs/"+f.SHA, nil, &v); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(v.Content)
}
func (a api) deployment(tenant, name string) (deploymentFile, error) {
	var d deploymentFile
	if !label.MatchString(name) {
		return d, errors.New("invalid application")
	}
	var v struct{ Content string }
	if err := a.call("GET", "/repos/"+tenant+"/deployments/contents/apps/"+name+".yaml?ref=main", nil, &v); err != nil {
		return d, err
	}
	raw, err := base64.StdEncoding.DecodeString(v.Content)
	if err != nil || decode(raw, &d) != nil || !d.validOwners() {
		return d, errors.New("invalid deployment")
	}
	return d, nil
}

func (a api) allowed(tenant, kind, name, user string, old, next []byte) error {
	denied := errors.New("owner approval required")
	if next != nil {
		if len(next) == 0 {
			return errors.New("empty file")
		}
		if _, err := resources(strings.TrimPrefix(a.url, "https://git."), tenant, kind, name, next); err != nil {
			return err
		}
	}
	switch kind {
	case "deployments":
		var prev, d deploymentFile
		if next == nil || decode(next, &d) != nil || len(d.Owners.Users) == 0 {
			return errors.New("owners.users required, stop with replicas: 0")
		}
		if old == nil {
			if !d.owns(user) {
				return denied
			}
		} else if decode(old, &prev) != nil || !prev.owns(user) {
			return denied
		}
		for _, u := range d.Owners.Users {
			if !a.member(tenant, u) {
				return errors.New("owners must be tenant members")
			}
		}
	case "publications":
		for _, b := range [][]byte{old, next} {
			if b == nil {
				continue
			}
			var p publication
			if decode(b, &p) != nil {
				return denied
			}
			if p.Application == "" && p.Visibility == "none" {
				if old == nil {
					return denied
				}
				continue
			}
			d, err := a.deployment(tenant, p.Application)
			if err != nil || !d.owns(user) {
				return denied
			}
		}
	case "network":
		d, err := a.deployment(tenant, name)
		if err != nil || !d.owns(user) {
			return denied
		}
		if next != nil {
			var cfg networkFile
			if decode(next, &cfg) != nil {
				return denied
			}
			var peers []string
			for _, r := range cfg.Ingress {
				peers = append(peers, r.From.Applications...)
			}
			for _, r := range cfg.Egress {
				peers = append(peers, r.To.Applications...)
			}
			for _, peer := range peers {
				if _, err = a.deployment(tenant, peer); err != nil {
					return errors.New("unknown peer")
				}
			}
		}
	default:
		return denied
	}
	return nil
}
func (a api) member(tenant, user string) bool {
	if !login.MatchString(user) || user == bot || strings.Contains(user, "..") {
		return false
	}
	var teams []struct {
		Name string
		ID   int
	}
	if a.call("GET", "/orgs/"+tenant+"/teams?limit=50", nil, &teams) != nil {
		return false
	}
	for _, t := range teams {
		if t.Name == "members" {
			var m struct {
				Login string

				Prohibit bool `json:"prohibit_login"`
			}
			return a.call("GET", fmt.Sprintf("/teams/%d/members/%s", t.ID, user), nil, &m) == nil && m.Login == user && !m.Prohibit
		}
	}
	return false
}
func (a api) review(tenant, kind string, pr pull) error {
	if pr.Draft || pr.Base.Ref != "main" || pr.Head.Repo.ID == 0 || pr.Head.Repo.ID != pr.Base.Repo.ID || pr.MergeBase != pr.Base.SHA || !shaPattern.MatchString(pr.Head.SHA) {
		return nil
	}
	path := "/repos/" + tenant + "/" + kind
	var comments []struct {
		Body string
		User struct{ Login string }
	}
	if err := a.call("GET", fmt.Sprintf("%s/issues/%d/comments?limit=50", path, pr.Number), nil, &comments); err != nil {
		return err
	}
	user := ""
	for _, c := range comments {
		if strings.TrimSpace(c.Body) == "/merge "+pr.Head.SHA {
			user = c.User.Login
		}
	}
	if user == "" || !a.member(tenant, user) {
		return nil
	}
	before, err := a.tree(path, pr.Base.SHA)
	if err != nil {
		return err
	}
	after, err := a.tree(path, pr.Head.SHA)
	if err != nil {
		return err
	}
	// Compare complete snapshots, including both sides of any rename.
	changed := 0
	prefix := map[string]string{"deployments": "apps/", "publications": "routes/", "network": ""}[kind]
	for key := range before {
		if _, ok := after[key]; !ok {
			after[key] = entry{}
		}
	}
	for key, f := range after {
		prev := before[key]
		if prev.SHA == f.SHA {
			continue
		}
		changed++
		name := strings.TrimSuffix(strings.TrimPrefix(key, prefix), ".yaml")
		if !label.MatchString(name) || key != prefix+name+".yaml" {
			return errors.New("invalid file path")
		}
		var old, next []byte
		if prev.SHA != "" {
			old, err = a.blob(path, prev)
			if err != nil {
				return err
			}
		}
		if f.SHA != "" {
			next, err = a.blob(path, f)
			if err != nil {
				return err
			}
		}
		if err = a.allowed(tenant, kind, name, user, old, next); err != nil {
			return err
		}
	}
	if changed == 0 {
		return nil
	}
	if kind == "network" || kind == "publications" {
		if err = a.exposure(tenant, kind, after); err != nil {
			return err
		}
	}
	return a.call("POST", fmt.Sprintf("%s/pulls/%d/merge", path, pr.Number), M{"Do": "fast-forward-only", "head_commit_id": pr.Head.SHA}, nil)
}
func (a api) poll(tenant, kind string) error {
	path := "/repos/" + tenant + "/" + kind
	var prs []pull
	if err := a.call("GET", path+"/pulls?state=open&limit=50", nil, &prs); err != nil {
		return err
	}
	for _, pr := range prs {
		if err := a.review(tenant, kind, pr); err != nil {
			fmt.Fprintf(os.Stderr, "%s #%d: %v\n", path, pr.Number, err)
		}
	}
	return nil
}
func Watch() error {
	dir := os.Getenv("CREDENTIALS_DIRECTORY")
	if dir == "" {
		return errors.New("missing credentials")
	}
	ip, err := os.ReadFile(dir + "/traefik")
	if err != nil {
		return err
	}
	a, err := connection(dir+"/access.json", dir+"/access-ca.crt", string(ip))
	if err != nil {
		return err
	}
	token, err := os.ReadFile(dir + "/owner")
	if err != nil {
		return err
	}
	a.key = strings.TrimSpace(string(token))
	tenants, err := os.ReadFile(dir + "/tenants")
	if err != nil {
		return err
	}
	for {
		for _, name := range strings.Fields(string(tenants)) {
			for _, repo := range []string{"deployments", "network", "publications"} {
				if err = a.poll(name, repo); err != nil {
					fmt.Fprintln(os.Stderr, err)
				}
			}
		}
		time.Sleep(12 * time.Second)
	}
}
func installWatcher() error {
	const unit = `[Unit]
After=network-online.target k3s.service
[Service]
DynamicUser=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
NoNewPrivileges=yes
LoadCredential=traefik:/etc/qlab/gitops/traefik
LoadCredential=owner:/etc/qlab/gitops/owner
LoadCredential=tenants:/etc/qlab/gitops/tenants
LoadCredential=access.json:/etc/qlab/access.json
LoadCredential=access-ca.crt:/etc/qlab/access-ca.crt
ExecStart=/opt/qlab/gitops watch-owners
Restart=always
RestartSec=10
[Install]
WantedBy=multi-user.target
`
	if err := os.WriteFile("/etc/systemd/system/qlab-owners.service", []byte(unit), 0644); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "qlab-owners"}, {"restart", "qlab-owners"}} {
		if err := exec.Command("systemctl", args...).Run(); err != nil {
			return err
		}
	}
	return nil
}
