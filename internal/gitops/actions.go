package gitops

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/manifests"
	"github.com/qlab-platform/qlab-core/internal/state"
)

// A one-shot repository runner for a fixed, trusted diagnostic workflow only.
// Never register a host executor at instance or organization scope.
const smokeFlow = `name: QLab smoke
on:
  workflow_dispatch:
jobs:
  verify:
    runs-on: qlab-smoke
    steps:
      - name: Check isolated runner
        run: |
          set -eu
          test "$(id -u)" != 0
          test ! -S /var/run/docker.sock
          test ! -e /var/run/secrets/kubernetes.io/serviceaccount/token
          echo "QLab Actions OK"
`

func ActionsTest(tenant, file string) error {
	if !label.MatchString(tenant) || tenant == "qlab" {
		return errors.New("invalid tenant")
	}
	raw, err := os.ReadFile(dir + "/tenants")
	if err != nil {
		return err
	}
	if !strings.Contains(" "+strings.TrimSpace(string(raw))+" ", " "+tenant+" ") {
		return errors.New("unknown tenant")
	}
	hashes := map[string]string{"amd64": "7f3cce915b922e6567272bf706d35c3b9cec6b69ed4d27340ace5cf52abdeefe", "arm64": "b8e844e0743eaa398ac875f3077223f14d07bd9dbe6ff08792bf2fd330ea9111"}
	binary, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if fmt.Sprintf("%x", sha256.Sum256(binary)) != hashes[runtime.GOARCH] {
		return errors.New("expected Forgejo Runner 12.13.3 for this node")
	}
	const path = "/opt/qlab/forgejo-runner"
	if err = state.Save(path, binary); err != nil {
		return err
	}
	if err = os.Chmod(path, 0755); err != nil {
		return err
	}
	a, err := connect()
	if err != nil {
		return err
	}
	slug := tenant + "/ci-smoke"
	repo := "/repos/" + slug
	if err = a.ensure(repo, "/orgs/"+tenant+"/repos", M{"name": "ci-smoke", "private": true, "auto_init": true, "default_branch": "main", "description": "QLab · Forgejo Actions smoke test"}); err != nil {
		return err
	}
	var info struct {
		Private     bool
		Actions     bool   `json:"has_actions"`
		Default     string `json:"default_branch"`
		Description string
	}
	if err = a.call("GET", repo, nil, &info); err != nil {
		return err
	}
	if !info.Private || !info.Actions || info.Default != "main" || info.Description != "QLab · Forgejo Actions smoke test" {
		return errors.New("expected private QLab diagnostic repository with Actions enabled")
	}
	var teams []struct{ Permission string }
	if err = a.call("GET", repo+"/teams", nil, &teams); err != nil {
		return err
	}
	for _, t := range teams {
		if t.Permission != "owner" && t.Permission != "read" {
			return errors.New("diagnostic repo must be writable only by owners")
		}
	}
	const workflow = ".forgejo/workflows/smoke.yaml"
	if err = a.file(slug, workflow, smokeFlow); err != nil {
		return err
	}
	var flow struct{ Content string }
	if err = a.call("GET", repo+"/contents/"+workflow+"?ref=main", nil, &flow); err != nil {
		return err
	}
	if flow.Content != base64.StdEncoding.EncodeToString([]byte(smokeFlow)) {
		return errors.New("unexpected diagnostic workflow")
	}
	if err = a.protect(slug, ""); err != nil {
		return err
	}
	const ns = "qlab-ci"
	if err = kubecli.Apply(M{"apiVersion": "v1", "kind": "Namespace", "metadata": M{"name": ns}}); err != nil {
		return err
	}
	name := "smoke-" + tenant
	labels := M{"app": name}
	peer := M{"namespaceSelector": M{"matchLabels": M{"kubernetes.io/metadata.name": "kube-system"}}, "podSelector": M{"matchLabels": M{"app.kubernetes.io/name": "traefik"}}}
	policy := M{"podSelector": M{"matchLabels": labels}, "policyTypes": []string{"Ingress", "Egress"}, "egress": []M{{"to": []M{peer}, "ports": []M{{"protocol": "TCP", "port": 8443}}}}}
	if err = kubecli.Apply(manifests.Object("networking.k8s.io/v1", "NetworkPolicy", ns, name, policy)); err != nil {
		return err
	}
	ca, err := os.ReadFile("/etc/qlab/access-ca.crt")
	if err != nil {
		return err
	}
	ip, err := os.ReadFile(dir + "/traefik")
	if err != nil {
		return err
	}
	var runner struct {
		UUID, Token string
		ID          int64
	}
	endpoint := repo + "/actions/runners"
	if err = a.call("POST", endpoint, M{"name": name, "ephemeral": true}, &runner); err != nil {
		return err
	}
	if runner.ID <= 0 || runner.Token == "" || runner.UUID == "" {
		return errors.New("no runner credentials")
	}
	defer func() {
		if e := a.call("DELETE", fmt.Sprintf("%s/%d", endpoint, runner.ID), nil, nil); e != nil && e != notFound {
			fmt.Fprintln(os.Stderr, e)
		}
	}()
	data := map[string][]byte{"token": []byte(runner.Token), "ca.crt": ca, "config.yaml": []byte("cache:\n  enabled: false\ncontainer:\n  docker_host: '-'\n")}
	if err = kubecli.Apply(M{"apiVersion": "v1", "kind": "Secret", "metadata": M{"name": name, "namespace": ns}, "data": data}); err != nil {
		return err
	}
	defer kubecli.Run(nil, "-n", ns, "delete", "secret", name, "--ignore-not-found")
	container := M{"name": "runner", "image": "quay.io/argoproj/argocd:v3.6.7", "workingDir": "/work", "command": []string{"/opt/runner", "--config", "/etc/runner/config.yaml", "one-job", "--wait", "--url", a.url, "--uuid", runner.UUID, "--token-url", "file:/etc/runner/token", "--label", "qlab-smoke:host"},
		"env":             []M{{"name": "HOME", "value": "/work"}, {"name": "SSL_CERT_FILE", "value": "/etc/runner/ca.crt"}},
		"resources":       M{"requests": M{"cpu": "20m", "memory": "32Mi"}, "limits": M{"cpu": "300m", "memory": "256Mi", "ephemeral-storage": "256Mi"}},
		"securityContext": M{"runAsUser": 999, "runAsNonRoot": true, "readOnlyRootFilesystem": true, "allowPrivilegeEscalation": false, "capabilities": M{"drop": []string{"ALL"}}, "seccompProfile": M{"type": "RuntimeDefault"}},
		"volumeMounts":    []M{{"name": "bin", "mountPath": "/opt/runner", "readOnly": true}, {"name": "config", "mountPath": "/etc/runner", "readOnly": true}, {"name": "work", "mountPath": "/work"}, {"name": "tmp", "mountPath": "/tmp"}}}
	spec := M{"restartPolicy": "Never", "automountServiceAccountToken": false, "enableServiceLinks": false, "securityContext": M{"fsGroup": 999}, "activeDeadlineSeconds": 180,
		"hostAliases": []M{{"ip": string(ip), "hostnames": []string{strings.TrimPrefix(a.url, "https://")}}}, "containers": []M{container}, "volumes": []M{{"name": "bin", "hostPath": M{"path": path, "type": "File"}}, {"name": "config", "secret": M{"secretName": name}}, {"name": "work", "emptyDir": M{"sizeLimit": "128Mi"}}, {"name": "tmp", "emptyDir": M{"sizeLimit": "32Mi"}}}}
	pod := manifests.Object("v1", "Pod", ns, name, spec)
	pod["metadata"].(M)["labels"] = labels
	if err = kubecli.Apply(pod); err != nil {
		return err
	}
	defer kubecli.Run(nil, "-n", ns, "delete", "pod", name, "--ignore-not-found", "--timeout=45s")
	if _, err = kubecli.Run(nil, "-n", ns, "wait", "--for=condition=Ready", "pod/"+name, "--timeout=60s"); err != nil {
		return err
	}
	var run struct{ ID int64 }
	if err = a.call("POST", repo+"/actions/workflows/smoke.yaml/dispatches", M{"ref": "main", "return_run_info": true}, &run); err != nil {
		return err
	}
	if run.ID == 0 {
		return errors.New("missing run ID")
	}
	fmt.Println("Dispatched", slug, run.ID)
	for i := 0; i < 45; i++ {
		time.Sleep(2 * time.Second)
		var result struct {
			Status string
			URL    string `json:"html_url"`
		}
		if err = a.call("GET", fmt.Sprintf("%s/actions/runs/%d", repo, run.ID), nil, &result); err != nil {
			return err
		}
		switch result.Status {
		case "success":
			fmt.Println("Workflow succeeded", result.URL)
			return nil
		case "failure", "cancelled", "skipped":
			return fmt.Errorf("workflow %s: %s", result.Status, result.URL)
		}
	}
	return errors.New("workflow timed out")
}
