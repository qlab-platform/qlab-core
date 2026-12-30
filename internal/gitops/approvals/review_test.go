package approvals

import (
	"errors"
	"strings"
	"testing"

	"github.com/qlab-platform/qlab-core/internal/clients/forgejo"
)

type fixture struct{ head, merged string }

func (f *fixture) Comments(_ string, _ int, visit func(forgejo.Comment)) error {
	for _, user := range []string{"developer", "operator"} {
		c := forgejo.Comment{Body: "/merge " + f.head}
		c.User.Login = user
		visit(c)
	}
	return nil
}
func (f *fixture) Tree(string, string) (forgejo.Tree, error) { return forgejo.Tree{}, nil }
func (f *fixture) Merge(_ string, _ int, sha string) error   { f.merged = sha; return nil }
func TestReviewRequiresEveryRoleAtCurrentHead(t *testing.T) {
	var pr Pull
	pr.Head.SHA = strings.Repeat("a", 40)
	pr.Base.SHA = strings.Repeat("b", 40)
	pr.MergeBase = pr.Base.SHA
	pr.Base.Ref = "main"
	pr.Base.Repo.ID = 1
	pr.Head.Repo.ID = 1
	f := &fixture{head: pr.Head.SHA}
	roles := []string{"deployments", "envs"}
	grants := map[string]string{"developer": "deployments"}
	denied := errors.New("denied")
	service := Service{Repository: f, Validate: func(string, string, string, Pull, forgejo.Tree, forgejo.Tree) ([]string, error) { return roles, nil }, Authorize: func(tenant, role, user string) error {
		if tenant == "acme" && grants[user] == role {
			return nil
		}
		return denied
	}}
	review := func() error { return service.Review("acme", "deployments", pr) }
	if !errors.Is(review(), denied) || f.merged != "" {
		t.Fatal("missing second approval")
	}
	grants["operator"] = "envs"
	if review() != nil || f.merged != pr.Head.SHA {
		t.Fatal("expected approved head")
	}
	f.merged = ""
	pr.Head.SHA = strings.Repeat("c", 40)
	if review() != nil || f.merged != "" {
		t.Fatal("reused old approvals")
	}
}
