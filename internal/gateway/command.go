package gateway

import (
	"github.com/qlab-platform/qlab-core/internal/workloads/endpoints"

	"crypto/rand"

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
)

type Repository struct {
	Domain string
	Nodes  map[string]Node
	Write  func(string, Node, bool) error
}
type Command struct {
	Open                   func() (Repository, error)
	Sync                   func([]string) error
	ConfigureNotifications func([]string) error
}

func (cmd Command) Run(args []string) error {
	if len(args) < 1 {
		return errors.New("gateway list | status [NAME] | dns | telegram | public-key NAME | enable NAME | disable NAME | remove NAME | sync")
	}
	if args[0] == "telegram" {
		return cmd.ConfigureNotifications(args)
	}
	if args[0] == "status" {
		if len(args) > 2 || len(args) == 2 && !endpoints.Name.MatchString(args[1]) {
			return errors.New("gateway status [NAME]")
		}
		b, err := Metrics()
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
		key, err := PeerKey(args[1])
		if err != nil {
			return err
		}
		fmt.Println(base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()))
		return nil
	}
	repo, err := cmd.Open()
	if err != nil {
		return err
	}
	domain, nodes := repo.Domain, repo.Nodes
	var installed string
	switch args[0] {
	case "upgrade":
		if len(args) != 2 {
			return errors.New("gateway upgrade NAME")
		}
		n, ok := nodes[args[1]]
		if !ok {
			return errors.New("not found")
		}
		return cmd.Run([]string{"install-gateway", "--name", args[1], "--ssh", "root@" + n.Endpoint})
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
		if e != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() || *target != "root@"+ip.String() || !endpoints.Name.MatchString(*name) || fs.NArg() != 0 {
			return errors.New("install-gateway --name ru-1 --ssh root@PUBLIC_IPV4 [--identity FILE] [--platform]")
		}
		for id, n := range nodes {
			if (id == *name) != (n.Endpoint == ip.String()) {
				return errors.New("gateway name or endpoint already registered")
			}
		}
		key, err := PeerKey(*name)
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
			ssh := exec.Command("ssh", append(opts, *target, "bash", "-s", "--", pub, nonce, domain, strconv.FormatBool(*platform || nodes[*name].Platform))...)
			ssh.Stdin = strings.NewReader(RemoteSetup)
			ssh.Stderr = os.Stderr
			out, e := ssh.Output()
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
		if !ValidKey(*peer) {
			return errors.New("invalid peer key")
		}
		n := Node{Enabled: true, PublicKey: *peer, Endpoint: ip.String(), Platform: *platform, Publications: true}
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
		if err = repo.Write(*name, n, false); err != nil {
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
			return errors.New("not found")
		}
		n.Enabled = args[0] == "enable"
		if err = repo.Write(args[1], n, args[0] == "remove"); err != nil {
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
	fmt.Print(ManualDNS(domain, names, tenants, nodes))
	if args[0] == "dns" {
		return nil
	}
	if err = cmd.Sync(tenants); err != nil {
		return err
	}
	if args[0] == "install-gateway" {
		for name, n := range nodes {
			if n.Enabled && name == installed {
				for i := 0; i < 12; i++ {
					raw, err := Metrics()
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
