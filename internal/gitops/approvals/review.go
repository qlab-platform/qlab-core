package approvals

import (
	"github.com/qlab-platform/qlab-core/internal/clients/forgejo"
	"github.com/qlab-platform/qlab-core/internal/identity"

	"errors"
	"strings"
)

type Repository interface {
	Comments(string, int, func(forgejo.Comment)) error
	Tree(string, string) (forgejo.Tree, error)
	Merge(string, int, string) error
}
type Service struct {
	Repository Repository
	SigningKey string
	Authorize  func(tenant, role, user string) error
	Validate   func(tenant, kind, path string, pr Pull, before, after forgejo.Tree) ([]string, error)
}

func (a Service) Review(tenant, kind string, pr Pull) error {
	if pr.Draft || pr.Base.Ref != "main" || pr.Head.Repo.ID == 0 || pr.Head.Repo.ID != pr.Base.Repo.ID || pr.MergeBase != pr.Base.SHA || !forgejo.ValidRevision(pr.Head.SHA) {
		return nil
	}
	path := "/repos/" + tenant + "/" + kind
	var approvals []string
	err := a.Repository.Comments(path, pr.Number, func(c forgejo.Comment) {
		if strings.TrimSpace(c.Body) == "/merge "+pr.Head.SHA {
			approvals = append(approvals, c.User.Login)
		} else if kind == "deployments" && c.User.Login == identity.Bot {
			if name := Approver(a.SigningKey, tenant, pr, c.Body); name != "" {
				approvals = append(approvals, name)
			}
		}
	})
	if err != nil {
		return err
	}
	if len(approvals) == 0 {
		return nil
	}
	before, err := a.Repository.Tree(path, pr.Base.SHA)
	if err != nil {
		return err
	}
	after, err := a.Repository.Tree(path, pr.Head.SHA)
	if err != nil {
		return err
	}
	roles, err := a.Validate(tenant, kind, path, pr, before, after)
	if err != nil {
		return err
	}
	if len(roles) == 0 {
		return errors.New("missing approval policy")
	}
	for _, role := range roles {
		for _, user := range approvals {
			err = a.Authorize(tenant, role, user)
			if err == nil {
				break
			}
		}
		if err != nil {
			return err
		}
	}
	return a.Repository.Merge(path, pr.Number, pr.Head.SHA)
}
