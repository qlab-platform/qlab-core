package gitops

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLocalGrants(t *testing.T) {
	for _, roles := range []string{"access", "administrators", "acme-admins", "unknown", "network, network", ""} {
		if _, err := parseGrants([]byte("users: {alex: {roles: [" + roles + "]}}")); err == nil {
			t.Errorf("accepted %q", roles)
		}
	}
	if _, err := parseGrants([]byte("users: {alex: {roles: [deployments, publications, network, envs, databases]}}")); err != nil {
		t.Fatal(err)
	}
}

func TestDeploymentMigration(t *testing.T) {
	raw := []byte("image: docker.io/test/app:1\nport: 80\nreplicas: 1\n")
	old := append([]byte("owners: {users: [bob]}\n"), raw...)
	if _, err := resources("qlab.test", "acme", "deployments", "shop", old); err != nil {
		t.Fatal(err)
	}
	for _, next := range [][]byte{nil, old} {
		if (api{}).allowed("acme", "deployments", "shop", old, next) == nil {
			t.Fatal("accepted deletion or obsolete owners")
		}
	}
	if err := (api{}).allowed("acme", "deployments", "shop", old, raw); err != nil {
		t.Fatal(err)
	}
}

func TestAccessReview(t *testing.T) {
	hash := "$argon2id$v=19$m=65536,t=3,p=2$" + base64.RawStdEncoding.EncodeToString(make([]byte, 16)) + "$" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	head, baseSHA, blob := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	for _, tc := range []struct {
		kind, groups, role, target string
		disabled, want             bool
	}{
		{"access", "acme, acme-admins", "network", "alex", false, true},
		{"access", "acme", "network", "alex", false, false},
		{"access", "acme, acme-admins", "network", "outsider", false, false},
		{"access", "acme, acme-admins", "acme-admins", "alex", false, false},
		{"deployments", "acme", "deployments", "alex", false, true},
		{"deployments", "acme", "network", "alex", false, false},
		{"deployments", "studio", "deployments", "alex", false, false},
		{"deployments", "acme", "deployments", "alex", true, false},
		{"deployments", "acme, acme-admins", "envs", "alex", false, false},
	} {
		t.Run(fmt.Sprint(tc), func(t *testing.T) {
			path := "/repos/acme/" + tc.kind
			file := "users.yaml"
			local := "users: {" + tc.target + ": {roles: [" + tc.role + "]}}"
			contents := local
			if tc.kind == "deployments" {
				file = "apps/shop.yaml"
				contents = "image: docker.io/test/app:1\nport: 80\nreplicas: 1"
			}
			merged := make(chan bool, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				out := json.NewEncoder(w)
				switch strings.TrimPrefix(r.URL.RequestURI(), "/api/v1") {
				case path + "/issues/1/comments?limit=50":
					out.Encode([]M{{"body": "/merge " + head, "user": M{"login": "alex"}}})
				case path + "/git/trees/" + baseSHA + "?recursive=true":
					out.Encode(M{"tree": []entry{}})
				case path + "/git/trees/" + head + "?recursive=true":
					out.Encode(M{"total_count": 1, "tree": []entry{{Path: file, SHA: blob, Type: "blob", Mode: "100644"}}})
				case path + "/git/blobs/" + blob:
					out.Encode(M{"content": []byte(contents)})
				case "/users/alex":
					out.Encode(M{"login": "alex"})
				case "/repos/qlab/users/contents/users.yaml?ref=main":
					raw := fmt.Sprintf("users: {alex: {displayname: Alex, email: alex@example.org, password: '%s', groups: [%s], disabled: %t}}", hash, tc.groups, tc.disabled)
					out.Encode(M{"type": "file", "content": []byte(raw)})
				case "/repos/acme/access/contents/users.yaml?ref=main":
					out.Encode(M{"type": "file", "content": []byte(local)})
				case path + "/pulls/1/merge":
					merged <- true
				default:
					t.Errorf("unexpected %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			pr := pull{Number: 1, MergeBase: baseSHA}
			pr.Head.SHA = head
			pr.Base.SHA = baseSHA
			pr.Base.Ref = "main"
			pr.Head.Repo.ID = 1
			pr.Base.Repo.ID = 1
			err := (api{url: srv.URL, client: srv.Client()}).review("acme", tc.kind, pr)
			if (err == nil) != tc.want || (len(merged) > 0) != tc.want {
				t.Fatalf("merge=%v err=%v", len(merged), err)
			}
		})
	}
}
