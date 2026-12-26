package gitops

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/acme/autocert"
)

func TestGatewayDomains(t *testing.T) {
	for _, z := range []string{"", "com", "co.uk", "test", "example.test", "example.ru", "api.tenant.net", "127.0.0.1", "*.site.com", "-a.com"} {
		if validZone(z, "lab.example.ru") {
			t.Errorf("accepted %q", z)
		}
	}
	if !validZone("tenant.co.uk", "example.ru") {
		t.Fatal("valid registrable domain rejected")
	}
	for _, cfg := range []string{
		"visibility: private\ndomains: [api.site.com]",
		"visibility: public\ndomains: [git.example.ru]",
		"visibility: public\ndomains: [example.com, example.com]",
		"visibility: public\ndomains: [127.0.0.1]",
		"defaultDomain: false",
		"gateways: []",
		"gateways: [ru-1, ru-1]",
	} {
		if _, err := route("example.ru", "acme", "shop", []byte("application: hello\n"+cfg)); err == nil {
			t.Errorf("accepted %q", cfg)
		}
	}
	if _, err := route("example.ru", "acme", "shop", []byte("application: hello\nvisibility: public\ndomains: [api.site.com]\ngateways: [ru-1]\ndefaultDomain: false")); err != nil {
		t.Fatal(err)
	}
}
func TestGatewayAccess(t *testing.T) {
	if _, err := parseGrants([]byte("users:\n  alice:\n    roles: [domains]")); err != nil {
		t.Fatal(err)
	}
	before := tree{"domains/site.com.yaml": {SHA: "abc"}}
	after := tree{"routes/api.yaml": {SHA: "xyz"}}
	roles := publicationRoles(before, after)
	if !slices.Contains(roles, "domains") || !slices.Contains(roles, "publications") {
		t.Fatal(roles)
	}
	if roles = publicationRoles(before, tree{}); !slices.Equal(roles, []string{"domains"}) {
		t.Fatal(roles)
	}
	a := api{url: "https://git.example.ru"}
	if a.challenge("acme", "site.com") == a.challenge("demo", "site.com") {
		t.Fatal("shared challenge")
	}
}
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
	routes := map[string]edgeTarget{"api.site.com": {Host: "shop.acme.apps.example.ru", Gateways: []string{"ru-1"}}, "git.example.ru": {Host: "git.example.ru", Platform: true}}
	s.table.Store(&edgeTable{routes, time.Now().Add(time.Minute)})
	node := edgeNode{Enabled: true, Publications: true}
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
	nodes := map[string]edgeNode{
		"ru-1": {Enabled: true, Endpoint: "192.0.2.1", Platform: true, Publications: true},
		"eu-1": {Enabled: true, Endpoint: "192.0.2.2", Publications: true},
		"off":  {Endpoint: "192.0.2.3", Platform: true, Publications: true},
	}
	dns := manualDNS("example.org", []string{"ru-1", "eu-1", "off"}, []string{"acme"}, nodes)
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
func TestSelfSeries(t *testing.T) {
	raw := "qlab_cpu_cores{tenant=\"self\",app=\"a\"} 1\n"
	if formatNamespace("tenant-self", raw) != raw {
		t.Fatal("tenant self affected")
	}
	if got := formatNamespace(selfNS, raw); got != "qlab_self_cpu_cores{namespace=\"qlab-self\",app=\"a\"} 1\n" {
		t.Fatal(got)
	}
}
func TestTelegramState(t *testing.T) {
	firing := true
	var events []string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			events = append(events, r.FormValue("text"))
			w.Write([]byte(`{"ok":true}`))
			return
		}
		if firing {
			w.Write([]byte(`{"status":"success","data":{"alerts":[{"state":"firing","labels":{"alertname":"GatewayDown","gateway":"ru-1"}}]}}`))
		} else {
			w.Write([]byte(`{"status":"success","data":{"alerts":[]}}`))
		}
	}))
	defer mock.Close()
	sent := map[string]string{}
	for _, v := range []bool{true, true, false, false} {
		firing = v
		if err := notifyOnce(mock.Client(), mock.URL, mock.URL, "-123", sent); err != nil {
			t.Fatal(err)
		}
	}
	if len(events) != 2 || !strings.Contains(events[0], "FIRING") || !strings.Contains(events[1], "RESOLVED") {
		t.Fatal(events)
	}
}
