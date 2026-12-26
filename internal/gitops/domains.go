package gitops

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"
	"k8s.io/apimachinery/pkg/util/validation"
)

type domainClaim struct{ Enabled bool }

func zone(host string) string {
	if len(validation.IsDNS1123Subdomain(host)) != 0 || net.ParseIP(host) != nil {
		return ""
	}
	for _, s := range strings.Split(host, ".") {
		if len(s) > 63 {
			return ""
		}
	}
	z, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return ""
	}
	return z
}
func validZone(host, base string) bool {
	return host != "" && zone(host) == host && host != zone(base) && !strings.HasSuffix(host, ".test") && !strings.HasSuffix(host, ".local")
}
func (p publication) validateEdge(base string) error {
	if p.Domains != nil && p.Visibility != "public" {
		return errors.New("custom domains require public visibility")
	}
	if p.DefaultDomain != nil && !*p.DefaultDomain && len(p.Domains) == 0 {
		return errors.New("defaultDomain false requires a custom domain")
	}
	if p.Gateways != nil && len(p.Gateways) == 0 {
		return errors.New("empty gateways")
	}
	for i, h := range p.Domains {
		if !validZone(zone(h), base) || slices.Contains(p.Domains[:i], h) {
			return errors.New("invalid or duplicate custom host")
		}
	}
	for i, g := range p.Gateways {
		if !label.MatchString(g) || slices.Contains(p.Gateways[:i], g) {
			return errors.New("invalid or duplicate gateway")
		}
	}
	return nil
}
func publicationRoles(before, after tree) []string {
	var roles []string
	for _, files := range []tree{before, after} {
		for k := range files {
			if before[k].SHA == after[k].SHA {
				continue
			}
			r := "publications"
			if strings.HasPrefix(k, "domains/") {
				r = "domains"
			}
			if !slices.Contains(roles, r) {
				roles = append(roles, r)
			}
		}
	}
	return roles
}
func (a api) challenge(tenant, z string) string {
	return fmt.Sprintf("qlab-verify=%x", sha256.Sum256([]byte(a.url+"/"+tenant+"/publications/"+z)))
}
func verifyZone(z, token string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	records, err := net.DefaultResolver.LookupTXT(ctx, "_qlab-verification."+z+".")
	if err != nil {
		return false
	}
	found := false
	for _, s := range records {
		if strings.HasPrefix(s, "qlab-verify=") {
			if s != token {
				return false
			}
			found = true
		}
	}
	return found
}
func (a api) checkDomains(tenant, path string, before, after tree, pr int) error {
	base := strings.TrimPrefix(a.url, "https://git.")
	claims := map[string]bool{}
	hosts := map[string]bool{}
	for k, f := range after {
		if f.SHA == "" || !strings.HasPrefix(k, "domains/") {
			continue
		}
		z := strings.TrimSuffix(strings.TrimPrefix(k, "domains/"), ".yaml")
		if k != "domains/"+z+".yaml" || !validZone(z, base) {
			return errors.New("use domains/<registrable-domain>.yaml")
		}
		b, err := a.blob(path, f)
		if err != nil {
			return err
		}
		var c domainClaim
		if decode(b, &c) != nil {
			return errors.New("expected enabled: true or false")
		}
		claims[z] = c.Enabled
		if c.Enabled && f.SHA != before[k].SHA && !verifyZone(z, a.challenge(tenant, z)) {
			endpoint := fmt.Sprintf("%s/issues/%d/comments", path, pr)
			body := fmt.Sprintf("Verify domain ownership before merging. Add DNS record\n\n`%s TXT %s`\n\nKeep this TXT record while using the domain.", "_qlab-verification."+z, a.challenge(tenant, z))
			var comments []struct{ Body string }
			if err = a.call("GET", endpoint+"?limit=50", nil, &comments); err != nil {
				return err
			}
			for _, comment := range comments {
				if comment.Body == body {
					return errors.New("waiting for DNS verification")
				}
			}
			if len(comments) < 50 {
				if err = a.call("POST", endpoint, M{"body": body}, nil); err != nil {
					return err
				}
			}
			return errors.New("waiting for DNS verification")
		}
	}
	for k, f := range after {
		if f.SHA == "" || !strings.HasPrefix(k, "routes/") {
			continue
		}
		b, err := a.blob(path, f)
		if err != nil {
			return err
		}
		var p publication
		if decode(b, &p) != nil {
			return errors.New("invalid route")
		}
		if p.Visibility == "none" {
			continue
		}
		for _, h := range p.Domains {
			if hosts[h] || (!claims[zone(h)] && f.SHA != before[k].SHA) {
				return fmt.Errorf("unclaimed or duplicate domain %s", h)
			}
			hosts[h] = true
		}
	}
	return nil
}

type edgeNode struct {
	Enabled      bool
	Endpoint     string
	PublicKey    string `yaml:"publicKey"`
	Platform     bool
	Publications bool
}

func (n edgeNode) valid() bool {
	ip, err := netip.ParseAddr(n.Endpoint)
	return err == nil && ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate() && keyOK(n.PublicKey)
}
func (a api) edgeSnapshot(slug string) (map[string][]byte, error) {
	path := "/repos/" + slug
	var ref struct{ Commit struct{ ID string } }
	if err := a.call("GET", path+"/branches/main", nil, &ref); err != nil {
		return nil, err
	}
	files, err := a.tree(path, ref.Commit.ID)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for k, f := range files {
		if !strings.HasSuffix(k, ".yaml") {
			continue
		}
		b, err := a.blob(path, f)
		if err != nil {
			return nil, err
		}
		out[k] = b
	}
	return out, nil
}
func (a api) nodes() (map[string]edgeNode, error) {
	files, err := a.edgeSnapshot("qlab/gateways")
	if err != nil {
		return nil, err
	}
	out := map[string]edgeNode{}
	for k, b := range files {
		if !strings.HasPrefix(k, "nodes/") {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(k, "nodes/"), ".yaml")
		var n edgeNode
		if !label.MatchString(name) || decode(b, &n) != nil || !n.valid() {
			return nil, fmt.Errorf("invalid gateway %s", k)
		}
		for _, old := range out {
			if n.PublicKey == old.PublicKey || n.Endpoint == old.Endpoint {
				return nil, errors.New("duplicate gateway identity")
			}
		}
		out[name] = n
	}
	return out, nil
}
