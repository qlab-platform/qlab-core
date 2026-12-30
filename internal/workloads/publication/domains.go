package publication

import (
	"errors"
	"net"
	"slices"
	"strings"

	"golang.org/x/net/publicsuffix"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/qlab-platform/qlab-core/internal/workloads/endpoints"
)

func Zone(host string) string {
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
func ValidZone(host, base string) bool {
	return host != "" && Zone(host) == host && host != Zone(base) && !strings.HasSuffix(host, ".test") && !strings.HasSuffix(host, ".local")
}
func (p Publication) validateEdge(base string) error {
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
		if !ValidZone(Zone(h), base) || slices.Contains(p.Domains[:i], h) {
			return errors.New("invalid or duplicate custom host")
		}
	}
	for i, g := range p.Gateways {
		if !endpoints.Name.MatchString(g) || slices.Contains(p.Gateways[:i], g) {
			return errors.New("invalid or duplicate gateway")
		}
	}
	return nil
}
