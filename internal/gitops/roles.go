package gitops

import (
	"errors"
	"fmt"
	"strings"

	"github.com/qlab-platform/qlab-core/internal/identity"
)

var tenantRepos = []string{"access", "deployments", "publications", "network"}

func (a reviewer) mainUsers(slug string) ([]byte, error) {
	var file struct {
		Content []byte
		Type    string
	}
	if err := a.Call("GET", "/repos/"+slug+"/contents/users.yaml?ref=main", nil, &file); err != nil {
		return nil, err
	}
	if file.Type != "file" || len(file.Content) > 500000 {
		return nil, errors.New("invalid users.yaml")
	}
	return file.Content, nil
}

func (a reviewer) globalUsers() (Directory, error) {
	raw, err := a.mainUsers(repo)
	if err != nil {
		return Directory{}, err
	}
	return identity.Merge(raw, User{Groups: []string{"forgejo-admins"}})
}

// Read main at approval time. A stale Forgejo team cannot restore revoked access.
func (a reviewer) authorize(tenant, kind, user string) error {
	if !identity.Login.MatchString(user) || strings.Contains(user, "..") || user == bot {
		return errors.New("invalid approver")
	}
	var account struct {
		Login      string
		Prohibited bool `json:"prohibit_login"`
	}
	if err := a.Call("GET", "/users/"+user, nil, &account); err != nil {
		return err
	}
	if account.Login != user || account.Prohibited {
		return errors.New("inactive approver")
	}
	d, err := a.globalUsers()
	if err != nil {
		return err
	}
	allowed, err := d.CanReview(user, tenant, kind, a.mainUsers)
	if err != nil {
		return err
	}
	if allowed {
		return nil
	}
	return fmt.Errorf("no permission for %s/%s", tenant, kind)
}

func (a reviewer) validateAccess(tenant, path string, before, after tree) error {
	const file = "users.yaml"
	f, ok := after[file]
	if !ok || f.SHA == before[file].SHA {
		return errors.New("must update users.yaml")
	}
	for k, v := range before {
		if k != file && after[k] != v {
			return errors.New("only users.yaml may change")
		}
	}
	for k := range after {
		if k != file && before[k].SHA == "" {
			return errors.New("only users.yaml may change")
		}
	}
	raw, err := a.Blob(path, f)
	if err != nil {
		return err
	}
	g, err := identity.ParseGrants(raw)
	if err != nil {
		return err
	}
	d, err := a.globalUsers()
	if err != nil {
		return err
	}

	for name := range g.Users {
		if !d.Active(name, tenant) {
			return fmt.Errorf("%s is not an active tenant member", name)
		}
	}
	return nil
}
