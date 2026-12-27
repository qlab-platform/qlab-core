package gateway

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/acme/autocert"
)

func TestGatewayRouting(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "shop.acme.apps.example.ru" {
			t.Error(r.Host)
		}
		w.WriteHeader(201)
	}))
	defer backend.Close()
	s := &edgeServer{domain: "example.ru", certs: &autocert.Manager{}, proxy: &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) {
		p.Out.URL.Scheme = "http"
		p.Out.URL.Host = backend.Listener.Addr().String()
	}}}
	routes := map[string]Target{"api.site.com": {Host: "shop.acme.apps.example.ru", Gateways: []string{"ru-1"}}, "git.example.ru": {Host: "git.example.ru", Platform: true}}
	s.table.Store(&edgeTable{routes, time.Now().Add(time.Minute)})
	node := Node{Enabled: true, Publications: true}
	for _, tc := range []struct {
		name, host, sni string
		want            int
	}{
		{"ru-1", "api.site.com", "api.site.com", 201},
		{"eu-1", "api.site.com", "api.site.com", 421},
		{"ru-1", "git.example.ru", "git.example.ru", 421},
		{"ru-1", "api.site.com", "git.example.ru", 421},
		{"ru-1", "unknown.site.com", "unknown.site.com", 421},
	} {
		r := httptest.NewRequest("GET", "https://"+tc.host+"/", nil)
		r.TLS = &tls.ConnectionState{ServerName: tc.sni}
		w := httptest.NewRecorder()
		s.handler(tc.name, node).ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%+v got %d", tc, w.Code)
		}
	}
	s.table.Store(&edgeTable{routes, time.Now().Add(-time.Minute)})
	if _, ok := s.lookup("ru-1", node, "api.site.com"); ok {
		t.Fatal("stale policy authorized")
	}
}

func TestManualDNS(t *testing.T) {
	nodes := map[string]Node{
		"ru-1": {Enabled: true, Endpoint: "192.0.2.1", Platform: true, Publications: true},
		"eu-1": {Enabled: true, Endpoint: "192.0.2.2", Publications: true},
		"off":  {Endpoint: "192.0.2.3", Platform: true, Publications: true},
	}
	dns := ManualDNS("example.org", []string{"ru-1", "eu-1", "off"}, []string{"acme"}, nodes)
	if !strings.Contains(dns, "git.example.org. CNAME platform-edge.example.org.") || strings.Contains(dns, "platform-edge.example.org. A 192.0.2.2") || strings.Contains(dns, "192.0.2.3") || !strings.Contains(dns, "*.acme.apps.example.org. CNAME edge.example.org.") {
		t.Fatal(dns)
	}
}

func TestGatewayLimits(t *testing.T) {
	var a edgeAudit
	for i := 0; i < 15; i++ {
		if !a.allow("192.0.2.1:42", true, 1) {
			t.Fatal(i)
		}
	}
	if a.allow("192.0.2.1:43", true, 2) {
		t.Fatal("port changed budget")
	}
	if !a.allow("192.0.2.2:43", true, 2) || !a.allow("192.0.2.1:43", false, 2) || !a.allow("192.0.2.1:43", true, 11) {
		t.Fatal("incorrect client, route or time isolation")
	}
}
