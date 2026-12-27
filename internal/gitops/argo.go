package gitops

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/state"

	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	kyaml "sigs.k8s.io/yaml"
)

// Official v3.6.7 manifests/core-install.yaml (see README for checksum).
//
//go:embed core.yaml.gz
var core []byte

func apply(obj any) error {
	if m, ok := obj.(M); ok && installing != nil {
		meta, _ := m["metadata"].(M)
		kind, _ := m["kind"].(string)
		name, _ := meta["name"].(string)
		if gvr, tracked := selfKinds[kind]; tracked && meta["namespace"] == selfNS {
			if m["apiVersion"] != gvr.GroupVersion().String() || name == "" {
				return fmt.Errorf("invalid managed %s manifest", kind)
			}
			return installing.reconcile(m, kind, name)
		}
	}
	data, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	_, err = kubecli.Run(data, "apply", "--server-side", "--field-manager=qlab-gitops", "-f", "-")
	return err
}
func metadata(name string) M { return M{"name": name, "namespace": "argocd"} }
func secret(name string, data map[string][]byte, labels M) error {
	m := metadata(name)
	if labels != nil {
		m["labels"] = labels
	}
	return apply(M{"apiVersion": "v1", "kind": "Secret", "metadata": m, "data": data})
}
func installCore(url string, admin User) error {
	if err := apply(M{"apiVersion": "v1", "kind": "Namespace", "metadata": M{"name": "argocd"}}); err != nil {
		return err
	}
	seed, err := yaml.Marshal(admin)
	if err != nil {
		return err
	}
	if err = secret("qlab-admin", map[string][]byte{"admin.yaml": seed, "domain": []byte(strings.TrimPrefix(url, "https://git."))}, nil); err != nil {
		return err
	}
	if err = apply(M{"apiVersion": "v1", "kind": "ConfigMap", "metadata": metadata("qlab-plugin"), "data": M{"plugin.yaml": `apiVersion: argoproj.io/v1alpha1
kind: ConfigManagementPlugin
metadata:
  name: qlab
spec:
  generate:
    command: ["/opt/qlab", "generate-gitops"]
`}}); err != nil {
		return err
	}
	ip, err := kubecli.Run(nil, "-n", "kube-system", "get", "svc", "traefik", "-o", "jsonpath={.spec.clusterIP}")
	if err != nil {
		return err
	}
	ca, err := os.ReadFile("/etc/qlab/access-ca.crt")
	if err != nil {
		return err
	}
	host := strings.TrimPrefix(url, "https://")
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	bin, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(bin))
	if err = os.MkdirAll("/opt/qlab", 0755); err != nil {
		return err
	}
	target := "/opt/qlab/gitops"
	if err = state.Save(target, bin); err != nil {
		return err
	}
	if err = os.Chmod(target, 0755); err != nil {
		return err
	}
	if err = gate(strings.TrimPrefix(host, "git."), sum); err != nil {
		return err
	}
	z, err := gzip.NewReader(bytes.NewReader(core))
	if err != nil {
		return err
	}
	defer z.Close()
	raw, err := io.ReadAll(z)
	if err != nil {
		return err
	}
	raw = bytes.ReplaceAll(raw, []byte("imagePullPolicy: Always"), []byte("imagePullPolicy: IfNotPresent"))
	var result bytes.Buffer
	for _, doc := range bytes.Split(raw, []byte("\n---\n")) {
		if len(bytes.TrimSpace(doc)) == 0 {
			continue
		}
		if bytes.Contains(doc, []byte("kind: Deployment\n")) && bytes.Contains(doc, []byte("\n  name: argocd-repo-server\n")) {
			var dep M
			if err = kyaml.Unmarshal(doc, &dep); err != nil {
				return err
			}
			tpl := dep["spec"].(M)["template"].(M)
			tpl["metadata"].(M)["annotations"] = M{"qlab.io/plugin": sum}
			spec := tpl["spec"].(M)
			spec["containers"].([]any)[0].(M)["imagePullPolicy"] = "IfNotPresent"
			spec["hostAliases"] = []M{{"ip": string(ip), "hostnames": []string{host}}}
			spec["volumes"] = append(spec["volumes"].([]any), M{"name": "qlab", "hostPath": M{"path": target, "type": "File"}}, M{"name": "qlab-tmp", "emptyDir": M{}}, M{"name": "qlab-config", "configMap": M{"name": "qlab-plugin"}}, M{"name": "seed", "secret": M{"secretName": "qlab-admin"}})
			spec["containers"] = append(spec["containers"].([]any), M{"name": "qlab", "image": "quay.io/argoproj/argocd:v3.6.7", "command": []string{"/var/run/argocd/argocd-cmp-server"}, "securityContext": M{"runAsUser": 999, "runAsNonRoot": true, "allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": M{"drop": []string{"ALL"}}}, "volumeMounts": []M{
				{"name": "var-files", "mountPath": "/var/run/argocd"}, {"name": "plugins", "mountPath": "/home/argocd/cmp-server/plugins"}, {"name": "qlab-tmp", "mountPath": "/tmp"}, {"name": "qlab", "mountPath": "/opt/qlab", "readOnly": true}, {"name": "seed", "mountPath": "/seed", "readOnly": true}, {"name": "qlab-config", "mountPath": "/home/argocd/cmp-server/config/plugin.yaml", "subPath": "plugin.yaml", "readOnly": true},
			}})
			doc, err = json.Marshal(dep)
			if err != nil {
				return err
			}
		} else if bytes.Contains(doc, []byte("\nkind: ConfigMap\n")) {
			var cm M
			if err = kyaml.Unmarshal(doc, &cm); err != nil {
				return err
			}
			switch cm["metadata"].(M)["name"] {
			case "argocd-tls-certs-cm":
				cm["data"] = M{host: string(ca)}
			case "argocd-cm":
				cm["data"] = M{"timeout.reconciliation": "30s", "timeout.reconciliation.jitter": "5s"}
			default:
				result.WriteString("---\n")
				result.Write(doc)
				result.WriteByte('\n')
				continue
			}
			doc, err = json.Marshal(cm)
			if err != nil {
				return err
			}
		}
		result.WriteString("---\n")
		result.Write(doc)
		result.WriteByte('\n')
	}
	if _, err = kubecli.Run(result.Bytes(), "-n", "argocd", "apply", "--server-side", "--field-manager=qlab-gitops", "-f", "-"); err != nil {
		return err
	}
	for _, r := range []string{"deployment/argocd-repo-server", "statefulset/argocd-application-controller"} {
		if _, err = kubecli.Run(nil, "-n", "argocd", "rollout", "status", r, "--timeout=6m"); err != nil {
			return err
		}
	}
	return nil
}
func app(a api, slug, ns, name string, kinds []M) error {
	url := a.url + "/" + slug + ".git"
	key, err := token("reader", "read:repository")
	if err != nil {
		return err
	}
	if err = secret("repo-"+strings.ReplaceAll(slug, "/", "-"), map[string][]byte{"type": []byte("git"), "url": []byte(url), "username": []byte(bot), "password": []byte(key)}, M{"argocd.argoproj.io/secret-type": "repository"}); err != nil {
		return err
	}
	server := "https://kubernetes.default.svc"
	dest := M{"server": server, "namespace": ns}
	if err = apply(M{"apiVersion": "argoproj.io/v1alpha1", "kind": "AppProject", "metadata": metadata(name), "spec": M{"sourceRepos": []string{url}, "destinations": []M{dest}, "namespaceResourceWhitelist": kinds}}); err != nil {
		return err
	}
	prune := strings.HasSuffix(slug, "/publications") || strings.HasSuffix(slug, "/network")
	err = apply(M{"apiVersion": "argoproj.io/v1alpha1", "kind": "Application", "metadata": metadata(name), "spec": M{"project": name, "destination": dest, "source": M{"repoURL": url, "targetRevision": "main", "path": ".", "plugin": M{"name": "qlab"}}, "syncPolicy": M{"automated": M{"selfHeal": true, "prune": prune, "allowEmpty": prune}, "syncOptions": []string{"ServerSideApply=true"}, "retry": M{"limit": 3}}}})
	if err == nil && (prune || strings.HasSuffix(slug, "/deployments") || slug == "qlab/resources") {
		_, err = kubecli.Run(nil, "-n", "argocd", "annotate", "applications.argoproj.io", name, "argocd.argoproj.io/refresh=hard", "--overwrite")
	}
	return err
}
func waitSync(name string) error {
	for end := time.Now().Add(4 * time.Minute); time.Now().Before(end); time.Sleep(4 * time.Second) {
		b, err := kubecli.Run(nil, "-n", "argocd", "get", "applications.argoproj.io", name, "-o", "jsonpath={.status.sync.status}")
		if err != nil {
			return err
		}
		if string(b) == "Synced" {
			return nil
		}
	}
	return fmt.Errorf("check Argo CD status for %s", name)
}
