package gitops

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/qlab-platform/qlab-core/internal/clients/forgejo"
	"github.com/qlab-platform/qlab-core/internal/environments/web"
)

// Exercise the browser -> bot comment -> watcher path without writing to Git.
func TestApproveAndMerge(t *testing.T) {
	base, head, blob := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	pr := pull{State: "open", Number: 8, MergeBase: base}
	pr.Head.SHA = head
	pr.Base.SHA = base
	pr.Base.Ref = "main"
	pr.Head.Repo.ID = 1
	pr.Base.Repo.ID = 1
	const path = "/repos/acme/deployments"
	comment := make(chan string, 1)
	merged := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out := json.NewEncoder(w)
		switch strings.TrimPrefix(r.URL.Path, "/api/v1") {
		case "/users/administrator":
			out.Encode(M{"login": "administrator"})
		case "/repos/qlab/users/contents/users.yaml":
			out.Encode(M{"type": "file", "content": []byte("users: {}")})
		case "/repos/acme/access/contents/users.yaml":
			out.Encode(M{"type": "file", "content": []byte("users: {administrator: {roles: [envs]}}")})
		case path + "/branches/main":
			out.Encode(M{"commit": M{"id": base}})
		case path + "/pulls/8":
			out.Encode(pr)
		case path + "/git/trees/" + base, path + "/git/trees/" + head:
			files := []entry{{Path: "apps/hello.yaml", Type: "blob", Mode: "100644", SHA: base}}
			if strings.HasSuffix(r.URL.Path, head) {
				files = append(files, entry{Path: "envs/hello.yaml", Type: "blob", Mode: "100644", SHA: blob})
			}
			out.Encode(M{"tree": files, "total_count": len(files)})
		case path + "/git/blobs/" + blob:
			out.Encode(M{"content": []byte("FLAG: true")})
		case path + "/issues/8/comments":
			if r.Method == "POST" {
				var m struct{ Body string }
				json.NewDecoder(r.Body).Decode(&m)
				select {
				case comment <- m.Body:
				default:
					t.Error("duplicate approval")
				}
			} else {
				select {
				case body := <-comment:
					out.Encode([]M{{"user": M{"login": bot}, "body": body}})
				default:
					t.Error("missing approval")
				}
			}
		case path + "/pulls/8/merge":
			var m map[string]string
			json.NewDecoder(r.Body).Decode(&m)
			merged <- m["head_commit_id"]
		default:
			t.Error(r.URL)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	s := envServer{reviewer: reviewer{Client: forgejo.Client{URL: srv.URL, HTTP: srv.Client(), Token: "test"}}, tenants: []string{"acme"}}
	in := edit{Tenant: "acme", Mode: "envs", App: "hello", Action: "approve", Base: base, Revision: base, PR: 8}
	if _, err := s.handle("administrator", in); err != web.ErrConflict || len(comment) != 0 {
		t.Fatal("stale approval", err)
	}
	in.Revision = head
	if _, err := s.handle("administrator", in); err != nil {
		t.Fatal(err)
	}
	if err := s.review("acme", "deployments", pr); err != nil {
		t.Fatal(err)
	}
	if len(merged) != 1 || <-merged != head {
		t.Fatal("wrong merge revision")
	}
}
