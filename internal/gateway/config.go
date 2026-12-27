package gateway

import (
	"encoding/base64"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"
)

type Node struct {
	Enabled      bool
	Endpoint     string
	PublicKey    string `yaml:"publicKey"`
	Platform     bool
	Publications bool
}

func (n Node) Valid() bool {
	ip, err := netip.ParseAddr(n.Endpoint)
	return err == nil && ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate() && ValidKey(n.PublicKey)
}
func ValidKey(s string) bool {
	b, e := base64.StdEncoding.Strict().DecodeString(s)
	return e == nil && len(b) == 32 && len(s) == 44 && s != base64.StdEncoding.EncodeToString(make([]byte, 32))
}

type Snapshot struct {
	Nodes  map[string]Node
	Routes map[string]Target
	Until  time.Time
}

func ManualDNS(domain string, names, tenants []string, nodes map[string]Node) string {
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
