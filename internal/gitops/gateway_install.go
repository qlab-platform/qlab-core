package gitops

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/qlab-platform/qlab-core/internal/clients/forgejo"
	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/config"
	"github.com/qlab-platform/qlab-core/internal/gateway"
	"github.com/qlab-platform/qlab-core/internal/notifications"
)

const edgeRepo = "/repos/qlab/gateways"

func (a edgeStore) writeNode(name string, n gateway.Node, remove bool) error {
	var ref struct{ Commit struct{ ID string } }
	if err := a.Call("GET", edgeRepo+"/branches/main", nil, &ref); err != nil {
		return err
	}
	path := "nodes/" + name + ".yaml"
	var curr struct {
		SHA     string
		Content []byte
	}
	err := a.Call("GET", edgeRepo+"/contents/"+path+"?ref="+ref.Commit.ID, nil, &curr)
	if err != nil && err != notFound {
		return err
	}
	b, err := yaml.Marshal(n)
	if err != nil {
		return err
	}
	file := M{"path": path, "operation": "create", "content": base64.StdEncoding.EncodeToString(b)}
	if curr.SHA != "" {
		var old gateway.Node
		if config.Decode(curr.Content, &old) != nil || n.Endpoint != old.Endpoint || n.PublicKey != old.PublicKey {
			return errors.New("remove previous gateway before changing identity")
		}
		if !remove && old == n {
			return nil
		}
		file["operation"] = "update"
		file["sha"] = curr.SHA
		if remove {
			file["operation"] = "delete"
			delete(file, "content")
		}
	} else if remove {
		return notFound
	}
	branch := "edge-" + strings.ToLower(rand.Text())
	title := "Configure gateway " + name
	if err = a.Call("POST", edgeRepo+"/branches", M{"old_ref_name": ref.Commit.ID, "new_branch_name": branch}, nil); err != nil {
		return err
	}
	var commit struct{ Commit struct{ SHA string } }
	if err = a.Call("POST", edgeRepo+"/contents", M{"branch": branch, "message": title, "files": []M{file}}, &commit); err != nil {
		return err
	}
	var pr pull
	if err = a.Call("POST", edgeRepo+"/pulls", M{"base": "main", "head": branch, "title": title}, &pr); err != nil {
		return err
	}
	if pr.Base.SHA != ref.Commit.ID || pr.Head.SHA != commit.Commit.SHA || !forgejo.ValidRevision(pr.Head.SHA) {
		return fmt.Errorf("review gateway PR #%d manually", pr.Number)
	}
	return a.Call("POST", fmt.Sprintf("%s/pulls/%d/merge", edgeRepo, pr.Number), M{"Do": "fast-forward-only", "head_commit_id": pr.Head.SHA, "delete_branch_after_merge": true}, nil)
}
func Gateway(args []string) error {
	cmd := gateway.Command{
		Open: func() (gateway.Repository, error) {
			a, err := connect()
			if err != nil {
				return gateway.Repository{}, err
			}
			nodes, err := edgeStore{a.Client}.nodes()
			return gateway.Repository{Domain: strings.TrimPrefix(a.URL, "https://git."), Nodes: nodes, Write: edgeStore{a.Client}.writeNode}, err
		},
		Sync:                   syncGateway,
		ConfigureNotifications: notifications.Configure,
	}
	return cmd.Run(args)
}
func syncGateway(tenants []string) error {
	image, err := kubecli.Run(nil, "-n", selfNS, "get", "deployment", accessWorker, "-o", "jsonpath={.spec.template.spec.containers[0].image}")
	if err != nil {
		return err
	}
	if err = installEdge(standalone{}, string(image), tenants); err != nil {
		return err
	}
	if err = installProm(standalone{}, string(image), tenants); err != nil {
		return err
	}
	return nil
}
func installEdge(resources applier, image string, names []string) error {
	in := gateway.Installation{
		LoadNodes: func() (string, map[string]gateway.Node, error) {
			a, err := connect()
			if err != nil {
				return "", nil, err
			}
			nodes, err := edgeStore{a.Client}.nodes()
			return strings.TrimPrefix(a.URL, "https://git."), nodes, err
		},
		DeployController: func(trust map[string][]byte) error { return deployController(resources, image, names, trust) },
	}
	return in.Apply(resources, image)
}
