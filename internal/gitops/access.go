package gitops

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"gopkg.in/yaml.v3"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

type deploymentFile struct {
	Metrics, Health, Ready, Startup *appEndpoint
	Image                           string
	Port                            int
	Replicas                        *int
	LegacyOwners                    yaml.Node `yaml:"owners"` // Read existing deployments during migration only.
	Resources                       workloadResources
}

type revision struct {
	SHA, Ref string
	Repo     struct{ ID int64 }
}
type pull struct {
	State, Title string
	Merged       bool
	Number       int
	Head, Base   revision
	Draft        bool
	MergeBase    string `json:"merge_base"`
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
	if err != nil || decode(raw, &d) != nil {
		return d, errors.New("invalid deployment")
	}
	return d, nil
}

func (a api) allowed(tenant, kind, name string, old, next []byte) error {
	denied := errors.New("invalid tenant configuration")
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
		var d deploymentFile
		if next == nil {
			return errors.New("stop with replicas: 0")
		}
		if decode(next, &d) != nil || d.LegacyOwners.Kind != 0 {
			return errors.New("remove owners and assign roles in access/users.yaml")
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
			_, err := a.deployment(tenant, p.Application)
			if err != nil {
				return denied
			}
		}
	case "network":
		_, err := a.deployment(tenant, name)
		if err != nil {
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
func (a api) review(tenant, kind string, pr pull) error {
	if pr.Draft || pr.Base.Ref != "main" || pr.Head.Repo.ID == 0 || pr.Head.Repo.ID != pr.Base.Repo.ID || pr.MergeBase != pr.Base.SHA || !shaPattern.MatchString(pr.Head.SHA) {
		return nil
	}
	path := "/repos/" + tenant + "/" + kind
	var approvals []string
	for page := 1; ; page++ {
		var comments []struct {
			Body string
			User struct{ Login string }
		}
		endpoint := fmt.Sprintf("%s/issues/%d/comments?limit=50", path, pr.Number)
		if page > 1 {
			endpoint += fmt.Sprintf("&page=%d", page)
		}
		if err := a.call("GET", endpoint, nil, &comments); err != nil {
			return err
		}
		for _, c := range comments {
			if strings.TrimSpace(c.Body) == "/merge "+pr.Head.SHA {
				approvals = append(approvals, c.User.Login)
			} else if kind == "deployments" && c.User.Login == bot {
				if name := a.webApprover(tenant, pr, c.Body); name != "" {
					approvals = append(approvals, name)
				}
			}
		}
		if len(comments) < 50 {
			break
		}
	}
	if len(approvals) == 0 {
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
	roles := []string{kind}
	if kind == "publications" {
		roles = publicationRoles(before, after)
		if len(roles) == 0 {
			return errors.New("empty change")
		}
		if err = a.checkDomains(tenant, path, before, after, pr.Number); err != nil {
			return err
		}
	}
	if kind == "deployments" {
		roles, err = a.deploymentRoles(tenant, before, after)
		if err != nil {
			return err
		}
	}
	if kind == "access" {
		if err = a.validateAccess(tenant, path, before, after); err != nil {
			return err
		}
	} else {
		if err = a.validateChanges(tenant, kind, path, before, after); err != nil {
			return err
		}
	}
	for _, role := range roles {
		for _, user := range approvals {
			err = a.authorize(tenant, role, user)
			if err == nil {
				break
			}
		}
		if err != nil {
			return err
		}
	}
	return a.call("POST", fmt.Sprintf("%s/pulls/%d/merge", path, pr.Number), M{"Do": "fast-forward-only", "head_commit_id": pr.Head.SHA}, nil)
}
func (a api) validateChanges(tenant, kind, path string, before, after tree) error {
	var err error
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
		if kind == "publications" && strings.HasPrefix(key, "domains/") {
			continue
		}
		if kind == "deployments" && (strings.HasPrefix(key, "envs/") || strings.HasPrefix(key, "secrets/")) {
			continue
		}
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
		if err = a.allowed(tenant, kind, name, old, next); err != nil {
			return err
		}
	}
	if changed == 0 {
		return errors.New("empty change")
	}
	if kind == "network" || kind == "publications" {
		if err = a.exposure(tenant, kind, after); err != nil {
			return err
		}
	}
	return nil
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
func watcherAPI(credential string) (api, []string, error) {
	dir := os.Getenv("CREDENTIALS_DIRECTORY")
	if dir == "" {
		return api{}, nil, errors.New("missing credentials")
	}
	ip, err := os.ReadFile(dir + "/traefik")
	if err != nil {
		return api{}, nil, err
	}
	a, err := connection(dir+"/access.json", dir+"/access-ca.crt", string(ip))
	if err != nil {
		return api{}, nil, err
	}
	token, err := os.ReadFile(dir + "/" + credential)
	if err != nil {
		return api{}, nil, err
	}
	a.key = strings.TrimSpace(string(token))
	if a.key == "" {
		return api{}, nil, errors.New("empty Forgejo credential")
	}
	tenants, err := os.ReadFile(dir + "/tenants")
	if err != nil {
		return api{}, nil, err
	}
	return a, strings.Fields(string(tenants)), nil
}
func Watch() error {
	a, tenants, err := watcherAPI("env-web")
	if err != nil {
		return err
	}
	return workerLoop("qlab-access", 12*time.Second, tenants, func(name string) error {
		var failures []error
		for _, repo := range tenantRepos {
			if err := a.poll(name, repo); err != nil {
				failures = append(failures, err)
			}
		}
		return errors.Join(failures...)
	})
}

// Stop the previous authorizer before enabling tenant-wide roles.
func retireOwners() error {
	const path = "/etc/systemd/system/qlab-owners.service"
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	if err := exec.Command("systemctl", "disable", "--now", "qlab-owners.service").Run(); err != nil {
		return err
	}
	return os.Remove(path)
}

// Validate the complete resulting environment, including unchanged siblings.
// Require independent role checks for mixed PRs and code using secrets.
func (a api) deploymentRoles(tenant string, before, after tree) ([]string, error) {
	var apps, envs bool
	targets := map[string]bool{}
	for k := range before {
		if _, ok := after[k]; !ok && strings.HasPrefix(k, "apps/") {
			return nil, errors.New("stop with replicas: 0")
		}
	}
	keys := map[string]bool{}
	for k := range before {
		keys[k] = true
	}
	for k := range after {
		keys[k] = true
	}
	for k := range keys {
		if before[k].SHA == after[k].SHA {
			continue
		}
		folder, file, _ := strings.Cut(k, "/")
		switch folder {
		case "apps":
			apps = true
			if after["secrets/"+file].SHA != "" || before["secrets/"+file].SHA != "" {
				envs = true
			}
		case "envs", "secrets":
			name := strings.TrimSuffix(file, ".yaml")
			if !label.MatchString(name) || file != name+".yaml" {
				return nil, errors.New("invalid env path")
			}
			targets[name] = true
			envs = true
		default:
			return nil, errors.New("unsupported deployment path")
		}
	}
	for app := range targets {
		if _, _, err := a.envFiles(tenant, app, after); err != nil {
			return nil, err
		}
	}
	var roles []string
	if apps {
		roles = append(roles, "deployments")
	}
	if envs {
		roles = append(roles, "envs")
	}
	if len(roles) == 0 {
		return nil, errors.New("no changes")
	}
	return roles, nil
}

// Only comments from the automation account can attest to an Authelia login.
// Bind them to this repository, PR and both revisions.
func approvalPrefix(tenant string, pr pull) string {
	return fmt.Sprintf("QLab Apps · Approve & Merge · %s/deployments#%d · %s → %s · ", tenant, pr.Number, pr.Head.SHA, pr.Base.SHA)
}

// Bind the identity even if a repository moderator edits the bot comment.
func (a api) approvalBody(tenant string, pr pull, user string) string {
	body := approvalPrefix(tenant, pr) + user
	key := a.approvalKey
	if key == "" {
		key = a.key
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(body))
	return body + fmt.Sprintf("\n\n<!-- qlab-approval %x -->", mac.Sum(nil))
}
func (a api) webApprover(tenant string, pr pull, body string) string {
	first, _, _ := strings.Cut(body, "\n")
	user, ok := strings.CutPrefix(first, approvalPrefix(tenant, pr))
	if !ok || user == bot || !login.MatchString(user) || !hmac.Equal([]byte(body), []byte(a.approvalBody(tenant, pr, user))) {
		return ""
	}
	return user
}
