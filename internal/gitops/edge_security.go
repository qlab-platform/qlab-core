package gitops

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/acme"
)

type rateBucket struct {
	start int64
	count int
}
type edgeAudit struct {
	mu                                 sync.Mutex
	clients                            map[string]rateBucket
	rejected, limited, failed, changes atomic.Uint64
	digest                             [32]byte
}

func (a *edgeAudit) allow(addr string, login bool, now int64) bool {
	ip, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	limit := 900
	if login {
		ip = "auth/" + ip
		limit = 15
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.clients == nil {
		a.clients = map[string]rateBucket{}
	}
	v, ok := a.clients[ip]
	if !ok && len(a.clients) >= 16384 {
		for k, b := range a.clients {
			if now-b.start >= 10 {
				delete(a.clients, k)
			}
		}
		if len(a.clients) >= 16384 {
			return false
		}
	}
	if !ok || now-v.start >= 10 {
		v = rateBucket{start: now}
	}
	v.count++
	a.clients[ip] = v
	return v.count <= limit
}
func (s *edgeServer) observePolicy(n edgeNode, routes map[string]edgeTarget) {
	b, _ := json.Marshal([]any{n, routes})
	d := sha256.Sum256(b)
	if s.audit.digest != d && s.audit.digest != [32]byte{} {
		s.audit.changes.Add(1)
	}
	s.audit.digest = d
}
func (s *edgeServer) auditMetrics(w http.ResponseWriter, id string) {
	for k, v := range map[string]uint64{"auth_failed": s.audit.failed.Load(), "rejected": s.audit.rejected.Load(), "limited": s.audit.limited.Load(), "policy_changes": s.audit.changes.Load()} {
		fmt.Fprintf(w, "qlab_gateway_%s_total{gateway=%q} %d\n", k, id, v)
	}
	if tbl := s.table.Load(); tbl != nil {
		for host := range tbl.routes {
			for _, suffix := range []string{"", "+rsa"} {
				raw, err := os.ReadFile("/cache/" + host + suffix)
				if err != nil {
					continue
				}
				for len(raw) > 0 {
					block, rest := pem.Decode(raw)
					if block == nil {
						break
					}
					raw = rest
					if block.Type != "CERTIFICATE" {
						continue
					}
					cert, e := x509.ParseCertificate(block.Bytes)
					if e == nil {
						fmt.Fprintf(w, "qlab_gateway_cert_expiry_seconds{gateway=%q,host=%q,variant=%q} %d\n", id, host, suffix, cert.NotAfter.Unix())
					}
					break
				}
			}
		}
	}
}

// Obtain the public account URI directly from the CA. Never export the account key.
func (s *edgeServer) accountURI() {
	for {
		time.Sleep(15 * time.Second)
		if !s.ready() {
			continue
		}
		raw, err := os.ReadFile("/cache/acme_account+key")
		if err != nil {
			continue
		}
		block, _ := pem.Decode(raw)
		if block == nil {
			return
		}
		key, err := x509.ParseECPrivateKey(block.Bytes)
		if err != nil {
			return
		}
		client := acme.Client{Key: key, HTTPClient: &http.Client{Transport: &http.Transport{DialContext: s.dialACME}, Timeout: 15 * time.Second}}
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		reg, err := client.GetReg(ctx, "")
		cancel()
		if err == nil && strings.HasPrefix(reg.URI, "https://acme-v02.api.letsencrypt.org/acme/acct/") {
			fmt.Printf("CAA edge 0 issue %q\n", "letsencrypt.org;accounturi="+reg.URI+";validationmethods=http-01,tls-alpn-01")
			return
		}
		time.Sleep(5 * time.Minute)
	}
}
