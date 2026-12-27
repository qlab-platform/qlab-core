package gitops

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/manifests"
)

const (
	accessWorker = "qlab-access"
	secretWorker = "qlab-secrets"
	heartbeat    = "/run/status/ready"
)

func workerLoop(name string, interval time.Duration, tenants []string, run func(string) error) error {
	if len(tenants) == 0 {
		return errors.New("missing tenants")
	}
	started := false
	for {
		ok := true
		for _, tenant := range tenants {
			if !label.MatchString(tenant) {
				return errors.New("invalid tenant")
			}
			if err := run(tenant); err != nil {
				fmt.Fprintln(os.Stderr, tenant, err)
				ok = false
			}
		}
		if ok {
			if err := os.WriteFile(heartbeat, []byte("ready"), 0600); err != nil {
				return err
			}
			if !started {
				fmt.Println(name, "first reconciliation completed for", len(tenants), "tenants")
				started = true
			}
		}
		time.Sleep(interval)
	}
}

func WorkerReady() error {
	st, err := os.Stat(heartbeat)
	if err != nil || time.Since(st.ModTime()) > 2*time.Minute {
		return errors.New("waiting for successful reconciliation")
	}
	return nil
}

func workerDeployment(name, image string, data map[string][]byte) M {
	command := "watch-access"
	if name == secretWorker {
		command = "sync-secrets"
	}
	b, _ := json.Marshal(data)
	labels := M{"app": name}
	container := M{"name": name, "image": image, "imagePullPolicy": "Never", "command": []string{"/opt/qlab/gitops", command},
		"env":             []M{{"name": "CREDENTIALS_DIRECTORY", "value": "/run/qlab"}},
		"readinessProbe":  M{"exec": M{"command": []string{"/opt/qlab/gitops", "worker-ready"}}, "periodSeconds": 10, "timeoutSeconds": 4},
		"securityContext": M{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": M{"drop": []string{"ALL"}}},
		"resources":       M{"requests": M{"cpu": "20m", "memory": "32Mi"}, "limits": M{"cpu": "1", "memory": "384Mi"}},
		"volumeMounts":    []M{{"name": "credentials", "mountPath": "/run/qlab", "readOnly": true}, {"name": "status", "mountPath": "/run/status"}}}
	pod := M{"containers": []M{container}, "enableServiceLinks": false, "serviceAccountName": name,
		"automountServiceAccountToken": name == secretWorker,
		"securityContext":              M{"runAsNonRoot": true, "runAsUser": 65532, "runAsGroup": 65532, "fsGroup": 65532, "seccompProfile": M{"type": "RuntimeDefault"}},
		"volumes": []M{{"name": "credentials", "secret": M{"secretName": name + "-credentials", "defaultMode": 0440}},
			{"name": "status", "emptyDir": M{"medium": "Memory", "sizeLimit": "1Mi"}}}}
	return manifests.Object("apps/v1", "Deployment", selfNS, name, M{"replicas": 1, "strategy": M{"type": "Recreate"}, "revisionHistoryLimit": 1, "selector": M{"matchLabels": labels}, "template": M{"metadata": M{"labels": labels, "annotations": M{"qlab/credentials": fmt.Sprintf("%x", sha256.Sum256(b))}}, "spec": pod}})
}

func workerPolicy(name string) M {
	// Forgejo is reached via its authenticated HTTPS endpoint on Traefik.
	egress := []M{{"toEndpoints": []M{{"matchLabels": M{"k8s:io.kubernetes.pod.namespace": "kube-system", "k8s:app.kubernetes.io/name": "traefik"}}}, "toPorts": []M{{"ports": []M{{"port": "8443", "protocol": "TCP"}, {"port": "443", "protocol": "TCP"}}}}}}
	if name == accessWorker || name == edgeControl {
		egress = append(egress, M{"toEndpoints": []M{{"matchLabels": M{"k8s:io.kubernetes.pod.namespace": "kube-system", "k8s:k8s-app": "kube-dns"}}}, "toPorts": []M{{"ports": []M{{"port": "53", "protocol": "UDP"}, {"port": "53", "protocol": "TCP"}}}}})
	}
	if name == secretWorker || name == edgeControl {
		egress = append(egress, M{"toEntities": []string{"kube-apiserver", "host"}, "toPorts": []M{{"ports": []M{{"port": "6443", "protocol": "TCP"}}}}})
	}
	return manifests.Object("cilium.io/v2", "CiliumNetworkPolicy", selfNS, name, M{"endpointSelector": M{"matchLabels": M{"app": name}}, "ingress": []M{}, "egress": egress})
}

func secretRoles(tenant string) []M {
	const group = "rbac.authorization.k8s.io"
	meta := M{"namespace": "tenant-" + tenant, "name": secretWorker}
	return []M{
		{"apiVersion": group + "/v1", "kind": "Role", "metadata": meta, "rules": []M{
			{"apiGroups": []string{""}, "resources": []string{"secrets"}, "verbs": []string{"list", "create", "delete"}},
			{"apiGroups": []string{""}, "resources": []string{"pods"}, "verbs": []string{"list"}},
			{"apiGroups": []string{"apps"}, "resources": []string{"deployments"}, "verbs": []string{"list"}},
		}},
		{"apiVersion": group + "/v1", "kind": "RoleBinding", "metadata": meta,
			"roleRef":  M{"apiGroup": group, "kind": "Role", "name": secretWorker},
			"subjects": []M{{"kind": "ServiceAccount", "name": secretWorker, "namespace": selfNS}}},
	}
}

func workerCredentials(name string, editor map[string][]byte, reader string) map[string][]byte {
	data := map[string][]byte{}
	for key, value := range editor {
		if key == "access.json" || key == "traefik" || key == "access-ca.crt" || key == "tenants" || strings.HasPrefix(key, "age-") {
			data[key] = value
		}
	}
	if name == accessWorker {
		data["env-web"] = editor["env-web"]
	} else {
		data["reader"] = []byte(reader)
	}
	return data
}

func installWorkers(resources applier, image string, tenants []string, editor map[string][]byte) error {
	reader, err := token("reader", "read:repository")
	if err != nil {
		return err
	}
	for _, tenant := range tenants {
		for _, r := range secretRoles(tenant) {
			if err := resources.Apply(r); err != nil {
				return err
			}
		}
	}
	for _, name := range []string{secretWorker, accessWorker} {
		data := workerCredentials(name, editor, reader)
		for _, resource := range []M{
			{"apiVersion": "v1", "kind": "ServiceAccount", "metadata": M{"namespace": selfNS, "name": name}, "automountServiceAccountToken": false},
			{"apiVersion": "v1", "kind": "Secret", "metadata": M{"namespace": selfNS, "name": name + "-credentials"}, "data": data},
			workerPolicy(name),
		} {
			if err = resources.Apply(resource); err != nil {
				return err
			}
		}
		// Avoid competing legacy and Kubernetes writers, including on upgrades.
		unit := "/etc/systemd/system/" + name + ".service"
		_, err = os.Lstat(unit)
		legacy := err == nil
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if legacy {
			if err = exec.Command("systemctl", "stop", name).Run(); err != nil {
				return err
			}
		}
		if err = resources.Apply(workerDeployment(name, image, data)); err != nil {
			return err
		}
		if _, err = kubecli.Run(nil, "-n", selfNS, "rollout", "status", "deployment/"+name, "--timeout=3m"); err != nil {
			return err
		}
		if legacy {
			if err = exec.Command("systemctl", "disable", name).Run(); err != nil {
				return err
			}
			if err = os.Remove(unit); err != nil {
				return err
			}
			if err = exec.Command("systemctl", "daemon-reload").Run(); err != nil {
				return err
			}
		}
	}
	return nil
}
