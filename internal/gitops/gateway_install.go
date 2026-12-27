package gitops

import (
	"crypto/ecdh"
	"crypto/rand"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/manifests"
	"github.com/qlab-platform/qlab-core/internal/state"

	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"
	"gopkg.in/yaml.v3"
)

//go:embed gateway.sh
var remoteSetup string

const edgeName = "qlab-gateway"
const edgeRepo = "/repos/qlab/gateways"

func keyOK(s string) bool {
	b, e := base64.StdEncoding.Strict().DecodeString(s)
	return e == nil && len(b) == 32 && len(s) == 44 && s != base64.StdEncoding.EncodeToString(make([]byte, 32))
}
func gatewayKey(name string) (*ecdh.PrivateKey, error) {
	if !label.MatchString(name) {
		return nil, errors.New("invalid gateway name")
	}
	path := dir + "/edge-peer-" + name + ".key"
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		key, e := ecdh.X25519().GenerateKey(rand.Reader)
		if e != nil {
			return nil, e
		}
		raw = key.Bytes()
		raw[0] &= 248
		raw[31] &= 127
		raw[31] |= 64
		err = state.Save(path, raw)
	}
	if err != nil {
		return nil, err
	}
	return ecdh.X25519().NewPrivateKey(raw)
}
func (a api) writeNode(name string, n edgeNode, remove bool) error {
	var ref struct{ Commit struct{ ID string } }
	if err := a.call("GET", edgeRepo+"/branches/main", nil, &ref); err != nil {
		return err
	}
	path := "nodes/" + name + ".yaml"
	var curr struct {
		SHA     string
		Content []byte
	}
	err := a.call("GET", edgeRepo+"/contents/"+path+"?ref="+ref.Commit.ID, nil, &curr)
	if err != nil && err != notFound {
		return err
	}
	b, err := yaml.Marshal(n)
	if err != nil {
		return err
	}
	file := M{"path": path, "operation": "create", "content": base64.StdEncoding.EncodeToString(b)}
	if curr.SHA != "" {
		var old edgeNode
		if decode(curr.Content, &old) != nil || n.Endpoint != old.Endpoint || n.PublicKey != old.PublicKey {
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
	if err = a.call("POST", edgeRepo+"/branches", M{"old_ref_name": ref.Commit.ID, "new_branch_name": branch}, nil); err != nil {
		return err
	}
	var commit struct{ Commit struct{ SHA string } }
	if err = a.call("POST", edgeRepo+"/contents", M{"branch": branch, "message": title, "files": []M{file}}, &commit); err != nil {
		return err
	}
	var pr pull
	if err = a.call("POST", edgeRepo+"/pulls", M{"base": "main", "head": branch, "title": title}, &pr); err != nil {
		return err
	}
	if pr.Base.SHA != ref.Commit.ID || pr.Head.SHA != commit.Commit.SHA || !shaPattern.MatchString(pr.Head.SHA) {
		return fmt.Errorf("review gateway PR #%d manually", pr.Number)
	}
	return a.call("POST", fmt.Sprintf("%s/pulls/%d/merge", edgeRepo, pr.Number), M{"Do": "fast-forward-only", "head_commit_id": pr.Head.SHA, "delete_branch_after_merge": true}, nil)
}
func Gateway(args []string) error {
	if len(args) < 1 {
		return errors.New("gateway list | status [NAME] | dns | telegram | public-key NAME | enable NAME | disable NAME | remove NAME | sync")
	}
	if args[0] == "telegram" {
		if len(args) != 1 || !term.IsTerminal(0) {
			return errors.New("run sudo qlab gateway telegram in an interactive terminal")
		}
		fmt.Print("Telegram bot token (hidden) > ")
		token, err := term.ReadPassword(0)
		fmt.Println()
		if err != nil || !botToken.Match(token) {
			return errors.New("invalid token format")
		}
		fmt.Print("Telegram chat ID (hidden) > ")
		id, err := term.ReadPassword(0)
		fmt.Println()
		if err != nil || !chatID.Match(id) {
			return errors.New("expected numeric chat ID")
		}
		if err = kubecli.Apply(M{"apiVersion": "v1", "kind": "Secret", "metadata": manifests.Meta(notifyName), "data": map[string][]byte{"token": token, "chat-id": id}}); err != nil {
			return errors.New("cannot update notifier secret")
		}
		fmt.Println("Saved. The notifier reloads credentials automatically.")
		return nil
	}
	if args[0] == "status" {
		if len(args) > 2 || len(args) == 2 && !label.MatchString(args[1]) {
			return errors.New("gateway status [NAME]")
		}
		b, err := gatewayMetrics()
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(b), "\n") {
			if len(args) == 1 || strings.Contains(line, fmt.Sprintf("gateway=%q", args[1])) {
				fmt.Println(line)
			}
		}
		return nil
	}
	if args[0] == "public-key" {
		if len(args) != 2 {
			return errors.New("gateway public-key NAME")
		}
		key, err := gatewayKey(args[1])
		if err != nil {
			return err
		}
		fmt.Println(base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()))
		return nil
	}
	a, err := connect()
	if err != nil {
		return err
	}
	nodes, err := a.nodes()
	if err != nil {
		return err
	}
	domain := strings.TrimPrefix(a.url, "https://git.")
	var installed string
	switch args[0] {
	case "upgrade":
		if len(args) != 2 {
			return errors.New("gateway upgrade NAME")
		}
		n, ok := nodes[args[1]]
		if !ok {
			return notFound
		}
		return Gateway([]string{"install-gateway", "--name", args[1], "--ssh", "root@" + n.Endpoint})
	case "install-gateway":
		fs := flag.NewFlagSet("install-gateway", flag.ContinueOnError)
		name := fs.String("name", "", "gateway name")
		target := fs.String("ssh", "", "root@IPv4")
		identity := fs.String("identity", "", "SSH key file")
		peer := fs.String("peer-key", "", "already provisioned VPS public key")
		platform := fs.Bool("platform", false, "allow git, auth and self services")
		if err = fs.Parse(args[1:]); err != nil {
			return err
		}
		ip, e := netip.ParseAddr(strings.TrimPrefix(*target, "root@"))
		if e != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() || *target != "root@"+ip.String() || !label.MatchString(*name) || fs.NArg() != 0 {
			return errors.New("install-gateway --name ru-1 --ssh root@PUBLIC_IPV4 [--identity FILE] [--platform]")
		}
		for id, n := range nodes {
			if (id == *name) != (n.Endpoint == ip.String()) {
				return errors.New("gateway name or endpoint already registered")
			}
		}
		key, err := gatewayKey(*name)
		if err != nil {
			return err
		}
		pub := base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
		if *peer == "" {
			nonce := rand.Text()
			opts := []string{"-S", "none", "-o", "PreferredAuthentications=publickey", "-o", "StrictHostKeyChecking=yes", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}
			if *identity != "" {
				opts = append(opts, "-i", *identity, "-o", "IdentitiesOnly=yes")
			}
			cmd := exec.Command("ssh", append(opts, *target, "bash", "-s", "--", pub, nonce, domain, strconv.FormatBool(*platform || nodes[*name].Platform))...)
			cmd.Stdin = strings.NewReader(remoteSetup)
			cmd.Stderr = os.Stderr
			out, e := cmd.Output()
			if e != nil {
				return fmt.Errorf("gateway SSH setup: %w", e)
			}
			*peer = strings.TrimSpace(string(out))
			confirm := exec.Command("ssh", append(opts, *target, "bash", "/etc/qlab-gateway/confirm.sh", nonce)...)
			confirm.Stderr = os.Stderr
			if err = confirm.Run(); err != nil {
				return fmt.Errorf("SSH proof failed, automatic rollback in 180 seconds: %w", err)
			}
		}
		if !keyOK(*peer) {
			return errors.New("invalid peer key")
		}
		n := edgeNode{Enabled: true, PublicKey: *peer, Endpoint: ip.String(), Platform: *platform, Publications: true}
		if old, ok := nodes[*name]; ok {
			n.Enabled = old.Enabled
			n.Publications = old.Publications
			if !*platform {
				n.Platform = old.Platform
			}
		}
		for id, other := range nodes {
			if id != *name && other.PublicKey == n.PublicKey {
				return errors.New("peer key already in use")
			}
		}
		if err = a.writeNode(*name, n, false); err != nil {
			return err
		}
		nodes[*name] = n
		installed = *name
	case "enable", "disable", "remove":
		if len(args) != 2 {
			return errors.New("expected gateway name")
		}
		n, ok := nodes[args[1]]
		if !ok {
			return notFound
		}
		n.Enabled = args[0] == "enable"
		if err = a.writeNode(args[1], n, args[0] == "remove"); err != nil {
			return err
		}
		nodes[args[1]] = n
		if args[0] == "remove" {
			delete(nodes, args[1])
		}
	case "sync":
	case "list", "dns":
	default:
		return errors.New("unknown gateway command")
	}
	raw, err := os.ReadFile(dir + "/tenants")
	if err != nil {
		return err
	}
	tenants := strings.Fields(string(raw))
	var names []string
	for k := range nodes {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		n := nodes[k]
		if args[0] != "dns" {
			fmt.Printf("%s %s enabled=%t platform=%t publications=%t\n", k, n.Endpoint, n.Enabled, n.Platform, n.Publications)
		}
	}
	if args[0] == "list" {
		return nil
	}
	fmt.Print(manualDNS(domain, names, tenants, nodes))
	if args[0] == "dns" {
		return nil
	}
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
	if args[0] == "install-gateway" {
		for name, n := range nodes {
			if n.Enabled && name == installed {
				for i := 0; i < 12; i++ {
					raw, err := gatewayMetrics()
					if err == nil && strings.Contains(string(raw), fmt.Sprintf("qlab_gateway_up{gateway=%q} 1", name)) {
						fmt.Println(name, "tunnel verified")
						return nil
					}
					time.Sleep(3 * time.Second)
				}
				return errors.New("gateway registered but tunnel check failed, check UDP 51820")
			}
		}
	}
	return nil
}

func installEdge(resources applier, image string, names []string) error {
	_, legacyErr := os.Stat(dir + "/edge.key")
	keys, err := filepath.Glob(dir + "/edge-peer-*.key")
	if err != nil {
		return err
	}
	if os.IsNotExist(legacyErr) && len(keys) == 0 {
		return nil
	}
	a, err := connect()
	if err != nil {
		return err
	}
	nodes, err := a.nodes()
	if err != nil {
		return err
	}
	var ids []string
	for k := range nodes {
		ids = append(ids, k)
	}
	sort.Strings(ids)
	// Keep the existing deployment and certificate PVC for the original peer.
	binding := dir + "/edge-primary"
	raw, err := os.ReadFile(binding)
	if os.IsNotExist(err) && len(ids) > 0 {
		if legacyErr == nil && len(ids) > 1 {
			return errors.New("migrate shared legacy WireGuard keys individually before enabling multiple peers")
		}
		raw = []byte(ids[0])
		if legacyErr == nil {
			old, e := os.ReadFile(dir + "/edge.key")
			if e != nil {
				return e
			}
			if e = state.Save(dir+"/edge-peer-"+ids[0]+".key", old); e != nil {
				return e
			}
		}
		if err = state.Save(binding, raw); err != nil {
			return err
		}
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	trust := map[string][]byte{}
	domain := strings.TrimPrefix(a.url, "https://git.")
	trust["access.json"], err = json.Marshal(M{"Domain": domain})
	if err != nil {
		return err
	}
	for k, p := range map[string]string{"access-ca.crt": "/etc/qlab/access-ca.crt", "roots": "/etc/ssl/certs/ca-certificates.crt", "apps-ca.crt": "/etc/qlab/apps-ca.crt", "traefik": dir + "/traefik"} {
		trust[k], err = os.ReadFile(p)
		if err != nil {
			return err
		}
	}
	if err = deployController(resources, image, names, trust); err != nil {
		return err
	}
	var apps []string
	for _, id := range ids {
		app := "qlab-edge-" + id
		if id == string(raw) {
			app = edgeName
		}
		n := nodes[id]
		if _, err = os.Stat(dir + "/edge-peer-" + id + ".key"); err != nil {
			return fmt.Errorf("enroll %s using install-gateway first", id)
		}
		key, err := gatewayKey(id)
		if err != nil {
			return err
		}
		data := map[string][]byte{"key": key.Bytes()}
		for k, v := range trust {
			if k != "access.json" {
				data[k] = v
			}
		}
		data["peer"], err = json.Marshal(n)
		if err != nil {
			return err
		}
		if err = deployPeer(resources, image, domain, app, id, n, data); err != nil {
			return err
		}
		apps = append(apps, app)
	}
	return state.Save(dir+"/edge-apps", []byte(strings.Join(apps, " ")))
}
func deployedEdges() []string {
	b, _ := os.ReadFile(dir + "/edge-apps")
	return strings.Fields(string(b))
}
func deployPeer(resources applier, image, domain, app, id string, n edgeNode, data map[string][]byte) error {
	c := M{"name": app, "image": image, "imagePullPolicy": "Never", "command": []string{"/opt/qlab/gitops", "serve-gateway"}, "env": []M{{"name": "QLAB_GATEWAY", "value": id}, {"name": "QLAB_DOMAIN", "value": domain}, {"name": "SSL_CERT_FILE", "value": "/run/qlab/roots"}, {"name": "CREDENTIALS_DIRECTORY", "value": "/run/qlab"}}, "securityContext": manifests.Hardened(), "resources": manifests.Resources("384Mi"),
		"volumeMounts":   []M{{"name": "credentials", "mountPath": "/run/qlab", "readOnly": true}, {"name": "cache", "mountPath": "/cache"}, {"name": "policy", "mountPath": "/run/policy", "readOnly": true}},
		"readinessProbe": M{"httpGet": M{"path": "/ready", "port": 9103}, "periodSeconds": 5}}
	volumes := []M{{"name": "policy", "configMap": M{"name": routeMap}}, {"name": "credentials", "secret": M{"secretName": app, "defaultMode": 0440}}, {"name": "cache", "persistentVolumeClaim": M{"claimName": app}}}
	policy := editorPolicy(M{"app": app})
	policy["metadata"] = manifests.Meta(app)
	spec := policy["spec"].(M)
	spec["ingress"] = []M{{"from": []M{{"podSelector": M{"matchLabels": M{"app": "prom-qlab"}}}}, "ports": []M{{"port": 9103}}}}
	egress := spec["egress"].([]M)
	spec["egress"] = []M{egress[0], M{"to": []M{{"ipBlock": M{"cidr": n.Endpoint + "/32"}}}, "ports": []M{{"port": 51820, "protocol": "UDP"}}}}
	if err := manifests.ApplyAll(resources, policy, manifests.PVC(app), manifests.Service(app, 9103), M{"apiVersion": "v1", "kind": "Secret", "metadata": manifests.Meta(app), "data": data}, manifests.Deployment(app, 65532, []M{c}, volumes, nil, data)); err != nil {
		return err
	}
	_, err := kubecli.Run(nil, "-n", selfNS, "rollout", "status", "deployment/"+app, "--timeout=2m")
	return err
}

func gatewayMetrics() ([]byte, error) {
	var out []byte
	for _, app := range deployedEdges() {
		ip, err := kubecli.Run(nil, "-n", selfNS, "get", "svc", app, "-o", "jsonpath={.spec.clusterIP}")
		if err != nil {
			return nil, err
		}
		data, err := kubecli.Run(nil, "-n", selfNS, "exec", "deploy/prom-qlab", "-c", "prometheus", "--", "wget", "-T", "6", "-qO-", "http://"+string(ip)+":9103/metrics")
		if err != nil {
			return nil, err
		}
		out = append(out, data...)
	}
	return out, nil
}

// Keep each CNAME pool homogeneous. A publications-only gateway must never
// receive traffic intended for a platform endpoint.
func manualDNS(domain string, names, tenants []string, nodes map[string]edgeNode) string {
	var b strings.Builder
	var apps, platform []string
	for _, id := range names {
		n := nodes[id]
		if !n.Enabled {
			continue
		}
		fmt.Fprintf(&b, "%s.edge.%s. A %s\n", id, domain, n.Endpoint)
		if n.Platform {
			platform = append(platform, n.Endpoint)
		}
		if n.Publications {
			apps = append(apps, n.Endpoint)
		}
	}
	pool := func(label string, ips []string) {
		for _, ip := range ips {
			fmt.Fprintf(&b, "%s.%s. A %s\n", label, domain, ip)
		}
	}
	label := "edge"
	pool(label, apps)
	if len(platform) > 0 {
		if !slices.Equal(platform, apps) {
			label = "platform-edge"
			pool(label, platform)
		}
		for _, h := range []string{"git", "auth", "grafana.self", "envs.self"} {
			fmt.Fprintf(&b, "%s.%s. CNAME %s.%s.\n", h, domain, label, domain)
		}
	}
	if len(apps) > 0 {
		for _, t := range tenants {
			fmt.Fprintf(&b, "*.%s.apps.%s. CNAME edge.%s.\n", t, domain, domain)
		}
	}
	return b.String()
}

// Report what the gateway actually exports. A counter cannot attest to the
// complete remote ruleset, so avoid claiming that the VPS is compliant.
func GatewayHealth() error {
	edges := deployedEdges()
	if len(edges) == 0 {
		fmt.Println("Gateway: not configured")
		return nil
	}
	b, err := gatewayMetrics()
	if err != nil {
		return err
	}
	n := 0
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "qlab_gateway_up{") || strings.HasPrefix(line, "qlab_gateway_https_up{") || strings.HasPrefix(line, "qlab_gateway_firewall_drops{") || strings.HasPrefix(line, "qlab_gateway_cert_expiry_seconds{") {
			fmt.Println(line)
			if strings.HasPrefix(line, "qlab_gateway_up{") && strings.HasSuffix(line, " 1") {
				n++
			}
		}
	}
	if n != len(edges) {
		return errors.New("gateway unavailable")
	}
	return nil
}
