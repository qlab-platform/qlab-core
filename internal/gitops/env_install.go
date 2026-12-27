package gitops

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/state"
)

func ensureSops() error {
	hashes := map[string]string{"arm64": "f66de6f528dca946e910d74fa36a62a7714c11d0db16bd3c9bd8acf73b66704b", "amd64": "14e2e1ba3bef31e74b70cf0b674f6443c80f6c5f3df15d05ffc57c34851b4998"}
	check := func(b []byte) bool { return fmt.Sprintf("%x", sha256.Sum256(b)) == hashes[runtime.GOARCH] }
	if b, err := os.ReadFile(sopsBin); err == nil && check(b) {
		return os.Chmod(sopsBin, 0755)
	}
	c := http.Client{Timeout: 2 * time.Minute}
	r, err := c.Get("https://github.com/getsops/sops/releases/download/v3.12.2/sops-v3.12.2.linux." + runtime.GOARCH)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	b, err := io.ReadAll(io.LimitReader(r.Body, 128<<20))
	if err != nil || r.StatusCode != 200 || !check(b) {
		return errors.New("SOPS download or checksum failed")
	}
	if err = state.Save(sopsBin, b); err != nil {
		return err
	}
	return os.Chmod(sopsBin, 0755)
}
func editorHost(url string) string {
	return "envs.self." + strings.TrimPrefix(url, "https://git.")
}

func installEnvs(a api, tenants []string) error {
	if err := ensureSops(); err != nil {
		return err
	}
	for _, t := range tenants {
		if !label.MatchString(t) {
			return errors.New("invalid tenant")
		}
		if _, err := identity(t); os.IsNotExist(err) {
			_, files, e := a.snapshot(t)
			if e != nil {
				return e
			}
			for path := range files {
				if strings.HasPrefix(path, "secrets/") {
					return fmt.Errorf("restore age key for %s", t)
				}
			}
			key, e := age.GenerateX25519Identity()
			if e != nil {
				return e
			}
			if e = state.Save(keyPath(t), []byte(key.String()+"\n")); e != nil {
				return e
			}
		} else if err != nil {
			return err
		}
	}
	ca, err := getPair(dir+"/apps-ca.json", "", nil)
	if err != nil {
		return err
	}
	pair, err := getPair(dir+"/env-tls.json", editorHost(a.url), &ca)
	if err != nil {
		return err
	}
	edge, err := getPair(dir+"/env-ingress.json", editorHost(a.url), &ca)
	if err != nil {
		return err
	}
	if err = deployEditor(a, tenants, ca.Cert, pair, edge); err != nil {
		return err
	}
	return nil
}

const selfNS = "qlab-self"
const editorName = "qlab-envs"

func deployEditor(a api, tenants []string, ca []byte, pair, edge keyPair) error {
	const ns = selfNS
	const name = editorName
	host := editorHost(a.url)
	image, err := importEditorImage()
	if err != nil {
		return err
	}
	tokenValue, err := token("env-web", "write:repository,read:user,write:issue")
	if err != nil {
		return err
	}
	conf, err := json.Marshal(M{"Domain": strings.TrimPrefix(a.url, "https://git.")})
	if err != nil {
		return err
	}
	data := map[string][]byte{"access.json": conf, "env.crt": pair.Cert, "env.key": pair.Key, "env-web": []byte(tokenValue), "tenants": []byte(strings.Join(tenants, " "))}
	for _, file := range []string{"traefik", "access-ca.crt"} {
		path := dir + "/" + file
		if file == "access-ca.crt" {
			path = "/etc/qlab/access-ca.crt"
		}
		if data[file], err = os.ReadFile(path); err != nil {
			return err
		}
	}
	for _, t := range tenants {
		if data["age-"+t], err = os.ReadFile(keyPath(t)); err != nil {
			return err
		}
	}
	labels := M{"app": name}
	meta := func() M { return M{"name": name, "namespace": ns} }
	svc := object("v1", "Service", ns, name, M{"selector": labels, "ports": []M{{"name": "https", "port": 443, "targetPort": 8444}}})
	svc["metadata"].(M)["annotations"] = M{
		"traefik.ingress.kubernetes.io/service.serversscheme":    "https",
		"traefik.ingress.kubernetes.io/service.serverstransport": ns + "-" + name + "@kubernetescrd",
	}
	path := M{"path": "/", "pathType": "Prefix", "backend": M{"service": M{"name": name, "port": M{"number": 443}}}}
	ingress := object("networking.k8s.io/v1", "Ingress", ns, name, M{
		"ingressClassName": "traefik", "tls": []M{{"hosts": []string{host}, "secretName": name + "-tls"}},
		"rules": []M{{"host": host, "http": M{"paths": []M{path}}}},
	})
	ingress["metadata"].(M)["annotations"] = M{"traefik.ingress.kubernetes.io/router.entrypoints": "websecure", "traefik.ingress.kubernetes.io/router.tls": "true"}
	for _, res := range []M{
		{"apiVersion": "v1", "kind": "Namespace", "metadata": M{"name": ns, "labels": M{"pod-security.kubernetes.io/enforce": "restricted"}}},
		editorPolicy(labels),
		{"apiVersion": "v1", "kind": "Secret", "metadata": M{"name": "editor-credentials", "namespace": ns}, "data": data},
		editorDeployment(image, labels, data),
		{"apiVersion": "v1", "kind": "Secret", "type": "kubernetes.io/tls", "metadata": M{"name": name + "-tls", "namespace": ns}, "data": map[string][]byte{"tls.crt": edge.Cert, "tls.key": edge.Key}},
		{"apiVersion": "v1", "kind": "Secret", "metadata": meta(), "data": map[string][]byte{"ca.crt": ca}},
		object("traefik.io/v1alpha1", "ServersTransport", ns, name, M{"serverName": host, "rootCAs": []M{{"secret": name}}}),
		svc,
		ingress,
	} {
		if err = apply(res); err != nil {
			return err
		}
	}
	if _, err = kubecli.Run(nil, "-n", ns, "rollout", "status", "deployment/"+name, "--timeout=3m"); err != nil {
		return err
	}
	if err = checkEditor(host, string(data["traefik"]), ca); err != nil {
		return err
	}
	if err = retireEditor(); err != nil {
		return err
	}
	if err = installWorkers(image, tenants, data); err != nil {
		return err
	}
	issuer, err := getPair(dir+"/apps-ca.json", "", nil)
	if err != nil {
		return err
	}
	if err = installEdge(image, tenants); err != nil {
		return err
	}
	return installMonitoring(image, tenants, data, issuer)
}
func editorDeployment(image string, labels M, credentials map[string][]byte) M {
	const mount = "/run/qlab"
	b, _ := json.Marshal(credentials)
	container := M{"name": "editor", "image": image, "imagePullPolicy": "Never",
		"env":             []M{{"name": "CREDENTIALS_DIRECTORY", "value": mount}},
		"ports":           []M{{"name": "https", "containerPort": 8444}},
		"readinessProbe":  M{"httpGet": M{"port": "https", "scheme": "HTTPS", "path": "/healthz"}, "periodSeconds": 3},
		"livenessProbe":   M{"httpGet": M{"port": "https", "scheme": "HTTPS", "path": "/healthz"}, "periodSeconds": 20},
		"resources":       M{"requests": M{"cpu": "20m", "memory": "32Mi"}, "limits": M{"cpu": "1", "memory": "384Mi"}},
		"securityContext": M{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": M{"drop": []string{"ALL"}}},
		"volumeMounts":    []M{{"name": "credentials", "mountPath": mount, "readOnly": true}}}
	pod := M{"containers": []M{container}, "enableServiceLinks": false, "automountServiceAccountToken": false,
		"securityContext": M{"runAsNonRoot": true, "runAsUser": 65532, "runAsGroup": 65532, "fsGroup": 65532, "seccompProfile": M{"type": "RuntimeDefault"}},
		"volumes":         []M{{"name": "credentials", "secret": M{"secretName": "editor-credentials", "defaultMode": 0440}}}}
	return object("apps/v1", "Deployment", selfNS, editorName, M{"replicas": 1, "revisionHistoryLimit": 2, "selector": M{"matchLabels": labels}, "template": M{"metadata": M{"labels": labels, "annotations": M{"qlab/credentials": fmt.Sprintf("%x", sha256.Sum256(b))}}, "spec": pod}})
}

func editorPolicy(labels M) M {
	peer := func(ns, k, v string) M {
		return M{"namespaceSelector": M{"matchLabels": M{"kubernetes.io/metadata.name": ns}}, "podSelector": M{"matchLabels": M{k: v}}}
	}
	traefik := peer("kube-system", "app.kubernetes.io/name", "traefik")
	return object("networking.k8s.io/v1", "NetworkPolicy", selfNS, editorName, M{
		"podSelector": M{"matchLabels": labels}, "policyTypes": []string{"Ingress", "Egress"},
		"ingress": []M{{"from": []M{traefik}, "ports": []M{{"port": 8444}}}},
		"egress": []M{
			{"to": []M{traefik}, "ports": []M{{"port": 8443}, {"port": 443}}},
			{"to": []M{peer("qlab-auth", "app", "authelia")}, "ports": []M{{"port": 9091}}},
			{"to": []M{peer("kube-system", "k8s-app", "kube-dns")}, "ports": []M{{"port": 53, "protocol": "UDP"}, {"port": 53, "protocol": "TCP"}}},
		},
	})
}

func checkEditor(host, ip string, ca []byte) error {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return errors.New("invalid editor CA")
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(ip, "443"))
	}}
	defer tr.CloseIdleConnections()
	c := http.Client{Transport: tr, Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for i := 0; i < 15; i++ {
		resp, err := c.Get("https://" + host + "/")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode >= 300 && resp.StatusCode < 400 && strings.HasPrefix(resp.Header.Get("Location"), "https://auth."+strings.TrimPrefix(host, "envs.self.")+"/") {
				return nil
			}
		}
		time.Sleep(2 * time.Second)
	}
	return fmt.Errorf("editor HTTPS/SSO check failed on %s", host)
}

func retireEditor() error {
	const unit = "/etc/systemd/system/qlab-envs.service"
	if _, err := os.Lstat(unit); err == nil {
		if err = exec.Command("systemctl", "disable", "--now", "qlab-envs.service").Run(); err != nil {
			return err
		}
		if err = os.Remove(unit); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	_, err := kubecli.Run(nil, "-n", "qlab-auth", "delete", "ingress/qlab-envs", "service/qlab-envs", "endpointslice/qlab-envs", "serverstransport.traefik.io/qlab-envs", "secret/qlab-envs", "secret/qlab-envs-tls", "--ignore-not-found")
	return err
}
