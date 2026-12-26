package gitops

import (
	"crypto/ecdh"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"

	"net/netip"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"time"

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
func gatewayKey() (*ecdh.PrivateKey, error) {
	path := dir + "/edge.key"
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
		err = save(path, raw)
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
		return errors.New("gateway list | status [NAME] | dns | public-key | enable NAME | disable NAME | remove NAME | sync")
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
	var pub string
	if args[0] == "public-key" || args[0] == "install-gateway" {
		key, err := gatewayKey()
		if err != nil {
			return err
		}
		pub = base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
	}
	if args[0] == "public-key" {
		fmt.Println(pub)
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
		if *peer == "" {
			opts := []string{"-o", "StrictHostKeyChecking=yes", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}
			if *identity != "" {
				opts = append(opts, "-i", *identity, "-o", "IdentitiesOnly=yes")
			}
			cmd := exec.Command("ssh", append(opts, *target, "bash", "-s", "--", pub)...)
			cmd.Stdin = strings.NewReader(remoteSetup)
			cmd.Stderr = os.Stderr
			out, e := cmd.Output()
			if e != nil {
				return fmt.Errorf("gateway SSH setup: %w", e)
			}
			*peer = strings.TrimSpace(string(out))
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
	image, err := kube(nil, "-n", selfNS, "get", "deployment", accessWorker, "-o", "jsonpath={.spec.template.spec.containers[0].image}")
	if err != nil {
		return err
	}
	if err = installEdge(string(image), tenants); err != nil {
		return err
	}
	if err = installProm(string(image), "qlab", tenants); err != nil {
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

func installEdge(image string, names []string) error {
	if _, err := os.Stat(dir + "/edge.key"); os.IsNotExist(err) {
		return nil
	}
	key, err := gatewayKey()
	if err != nil {
		return err
	}
	reader, err := token("reader", "read:repository")
	if err != nil {
		return err
	}
	data := map[string][]byte{"key": key.Bytes(), "reader": []byte(reader), "tenants": []byte(strings.Join(names, " "))}
	for k, p := range map[string]string{"access-ca.crt": "/etc/qlab/access-ca.crt", "roots": "/etc/ssl/certs/ca-certificates.crt", "apps-ca.crt": "/etc/qlab/apps-ca.crt", "traefik": dir + "/traefik"} {
		data[k], err = os.ReadFile(p)
		if err != nil {
			return err
		}
	}
	data["access.json"], err = kube(nil, "-n", selfNS, "get", "secret", "qlab-access-credentials", "-o", "jsonpath={.data.access\\.json}")
	if err != nil {
		return err
	}
	data["access.json"], err = base64.StdEncoding.DecodeString(string(data["access.json"]))
	if err != nil {
		return err
	}
	c := M{"name": edgeName, "image": image, "imagePullPolicy": "Never", "command": []string{"/opt/qlab/gitops", "serve-gateway"}, "env": []M{{"name": "SSL_CERT_FILE", "value": "/run/qlab/roots"}, {"name": "CREDENTIALS_DIRECTORY", "value": "/run/qlab"}}, "securityContext": hardened(), "resources": monResources("384Mi"),
		"volumeMounts":   []M{{"name": "credentials", "mountPath": "/run/qlab", "readOnly": true}, {"name": "cache", "mountPath": "/cache"}},
		"readinessProbe": M{"httpGet": M{"path": "/ready", "port": 9103}, "periodSeconds": 5}}
	volumes := []M{{"name": "credentials", "secret": M{"secretName": edgeName, "defaultMode": 0440}}, {"name": "cache", "persistentVolumeClaim": M{"claimName": edgeName}}}
	policy := editorPolicy(M{"app": edgeName})
	policy["metadata"] = monMeta(edgeName)
	spec := policy["spec"].(M)
	spec["ingress"] = []M{{"from": []M{{"podSelector": M{"matchLabels": M{"app": "prom-qlab"}}}}, "ports": []M{{"port": 9103}}}}
	egress := spec["egress"].([]M)
	egress[1] = M{"to": []M{{"ipBlock": M{"cidr": "0.0.0.0/0", "except": []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16"}}}}, "ports": []M{{"port": 51820, "protocol": "UDP"}, {"port": 443}}}
	if err = monApply(policy, monPVC(edgeName), monService(edgeName, 9103), M{"apiVersion": "v1", "kind": "Secret", "metadata": monMeta(edgeName), "data": data}, monDeploy(edgeName, 65532, []M{c}, volumes, nil, data)); err != nil {
		return err
	}
	_, err = kube(nil, "-n", selfNS, "rollout", "status", "deployment/"+edgeName, "--timeout=2m")
	return err
}

func gatewayMetrics() ([]byte, error) {
	ip, err := kube(nil, "-n", selfNS, "get", "svc", edgeName, "-o", "jsonpath={.spec.clusterIP}")
	if err != nil {
		return nil, err
	}
	return kube(nil, "-n", selfNS, "exec", "deploy/prom-qlab", "-c", "prometheus", "--", "wget", "-T", "6", "-qO-", "http://"+string(ip)+":9103/metrics")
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
