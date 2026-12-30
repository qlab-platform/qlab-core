package gitops

import (
	"github.com/qlab-platform/qlab-core/internal/clients/forgejo"

	"crypto/rand"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/config"
	"github.com/qlab-platform/qlab-core/internal/gateway"
	"github.com/qlab-platform/qlab-core/internal/manifests"
	"github.com/qlab-platform/qlab-core/internal/notifications"

	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"
	"gopkg.in/yaml.v3"
)

const edgeRepo = "/repos/qlab/gateways"

func (a api) writeNode(name string, n gateway.Node, remove bool) error {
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
		if err != nil || !notifications.BotToken.Match(token) {
			return errors.New("invalid token format")
		}
		fmt.Print("Telegram chat ID (hidden) > ")
		id, err := term.ReadPassword(0)
		fmt.Println()
		if err != nil || !notifications.ChatID.Match(id) {
			return errors.New("expected numeric chat ID")
		}
		if err = kubecli.Apply(M{"apiVersion": "v1", "kind": "Secret", "metadata": manifests.Meta(notifications.Name), "data": map[string][]byte{"token": token, "chat-id": id}}); err != nil {
			return errors.New("cannot update notifier secret")
		}
		fmt.Println("Saved. The notifier reloads credentials automatically.")
		return nil
	}
	if args[0] == "status" {
		if len(args) > 2 || len(args) == 2 && !label.MatchString(args[1]) {
			return errors.New("gateway status [NAME]")
		}
		b, err := gateway.Metrics()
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
		key, err := gateway.PeerKey(args[1])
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
	domain := strings.TrimPrefix(a.URL, "https://git.")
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
		key, err := gateway.PeerKey(*name)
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
			cmd.Stdin = strings.NewReader(gateway.RemoteSetup)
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
		if !gateway.ValidKey(*peer) {
			return errors.New("invalid peer key")
		}
		n := gateway.Node{Enabled: true, PublicKey: *peer, Endpoint: ip.String(), Platform: *platform, Publications: true}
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
	fmt.Print(gateway.ManualDNS(domain, names, tenants, nodes))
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
					raw, err := gateway.Metrics()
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
	in := gateway.Installation{
		LoadNodes: func() (string, map[string]gateway.Node, error) {
			a, err := connect()
			if err != nil {
				return "", nil, err
			}
			nodes, err := a.nodes()
			return strings.TrimPrefix(a.URL, "https://git."), nodes, err
		},
		DeployController: func(trust map[string][]byte) error { return deployController(resources, image, names, trust) },
	}
	return in.Apply(resources, image)
}
