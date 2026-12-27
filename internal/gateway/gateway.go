package gateway

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/qlab-platform/qlab-core/internal/workloads/endpoints"

	proxyproto "github.com/pires/go-proxyproto"
	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

// Each gateway gets a separate in-process IP stack. A peer can only reach
// listeners on this stack, never a socket on the K3s host.
type edgeTunnel struct {
	node    Node
	dev     *device.Device
	stack   *netstack.Net
	servers []*http.Server
}
type Target struct {
	Host     string
	Gateways []string
	Platform bool
}
type edgeTable struct {
	routes  map[string]Target
	expires time.Time
}
type edgeServer struct {
	audit   edgeAudit
	mu      sync.RWMutex
	tunnels map[string]*edgeTunnel
	table   atomic.Pointer[edgeTable]
	certs   *autocert.Manager
	proxy   *httputil.ReverseProxy
	domain  string
	key     []byte
}

func (s *edgeServer) lookup(name string, n Node, host string) (Target, bool) {
	table := s.table.Load()
	if table == nil || time.Now().After(table.expires) || !n.Enabled {
		return Target{}, false
	}
	t, ok := table.routes[host]
	return t, ok && (t.Platform && n.Platform || !t.Platform && n.Publications) && (len(t.Gateways) == 0 || slices.Contains(t.Gateways, name))
}

func (s *edgeServer) handler(name string, n Node) http.Handler {
	redirect := s.certs.HTTPHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://"+strings.TrimSuffix(r.Host, ":80")+r.URL.RequestURI(), http.StatusPermanentRedirect)
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := strings.ToLower(r.Host)
		if r.TLS == nil {
			host = strings.TrimSuffix(host, ":80")
		} else {
			host = strings.TrimSuffix(host, ":443")
		}
		if host == "edge."+s.domain && r.URL.Path == "/healthz" && r.TLS == nil {
			if s.ready() {
				w.WriteHeader(204)
			} else {
				w.WriteHeader(503)
			}
			return
		}
		t, ok := s.lookup(name, n, host)
		if !ok || r.TLS != nil && !strings.EqualFold(host, r.TLS.ServerName) {
			s.audit.rejected.Add(1)
			http.Error(w, "unknown route", 421)
			return
		}
		if r.TLS == nil {
			redirect.ServeHTTP(w, r)
			return
		}
		if !s.audit.allow(r.RemoteAddr, t.Host == "auth."+s.domain && r.URL.Path == "/api/firstfactor", time.Now().Unix()) {
			s.audit.limited.Add(1)
			w.Header().Set("Retry-After", "10")
			http.Error(w, "rate limit", 429)
			return
		}
		r.Host = t.Host
		s.proxy.ServeHTTP(w, r)
	})
}
func (t *edgeTunnel) close() {
	for _, srv := range t.servers {
		srv.Close()
	}
	t.dev.Close()
}
func (s *edgeServer) start(name string, n Node) (*edgeTunnel, error) {
	addr := netip.MustParseAddr("10.77.0.1")
	tun, stack, err := netstack.CreateNetTUN([]netip.Addr{addr}, nil, 1280)
	if err != nil {
		return nil, err
	}
	d := device.NewDevice(tun, conn.NewDefaultBind(), device.NewLogger(device.LogLevelError, "gateway "+name+" "))
	t := &edgeTunnel{node: n, dev: d, stack: stack}
	peer, err := base64.StdEncoding.DecodeString(n.PublicKey)
	if err != nil {
		t.close()
		return nil, err
	}
	cfg := fmt.Sprintf("private_key=%x\npublic_key=%x\nendpoint=%s:51820\nallowed_ip=10.77.0.2/32\npersistent_keepalive_interval=25\n", s.key, peer, n.Endpoint)
	if err = d.IpcSet(cfg); err != nil {
		t.close()
		return nil, errors.New("WireGuard configuration failed")
	}
	if err = d.Up(); err != nil {
		t.close()
		return nil, err
	}
	for _, port := range []uint16{80, 443} {
		l, err := stack.ListenTCPAddrPort(netip.AddrPortFrom(addr, port))
		if err != nil {
			t.close()
			return nil, err
		}
		var ln net.Listener = &proxyproto.Listener{Listener: l, ReadHeaderTimeout: 5 * time.Second, ConnPolicy: func(proxyproto.ConnPolicyOptions) (proxyproto.Policy, error) { return proxyproto.REQUIRE, nil }}
		srv := &http.Server{Handler: s.handler(name, n), ReadHeaderTimeout: 45 * time.Second, IdleTimeout: 90 * time.Second}
		if port == 443 {
			cfg := s.certs.TLSConfig()
			cfg.MinVersion = tls.VersionTLS12
			cfg.NextProtos = []string{"h2", "http/1.1", acme.ALPNProto}
			cfg.GetCertificate = func(ch *tls.ClientHelloInfo) (*tls.Certificate, error) {
				if _, ok := s.lookup(name, n, strings.ToLower(ch.ServerName)); !ok {
					s.audit.rejected.Add(1)
					return nil, errors.New("host not published")
				}
				return s.certs.GetCertificate(ch)
			}
			ln = tls.NewListener(ln, cfg)
		}
		t.servers = append(t.servers, srv)
		go func() {
			if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				fmt.Fprintln(os.Stderr, name, err)
			}
		}()
	}
	return t, nil
}
func (s *edgeServer) ready() bool {
	tbl := s.table.Load()
	return tbl != nil && time.Now().Before(tbl.expires)
}
func (s *edgeServer) metrics(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	items := map[string]*edgeTunnel{}
	for name, t := range s.tunnels {
		items[name] = t
	}
	s.mu.RUnlock()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	for name, t := range items {
		s.auditMetrics(w, name)
		raw, err := t.dev.IpcGet()
		if err != nil {
			continue
		}
		up := 0
		for _, line := range strings.Split(raw, "\n") {
			k, v, _ := strings.Cut(line, "=")
			switch k {
			case "rx_bytes", "tx_bytes", "last_handshake_time_sec":
				x, err := strconv.ParseInt(v, 10, 64)
				if err != nil {
					continue
				}
				fmt.Fprintf(w, "qlab_gateway_%s{gateway=%q} %d\n", k, name, x)
				if k == "last_handshake_time_sec" && time.Since(time.Unix(x, 0)) < 3*time.Minute {
					up = 1
				}
			}
		}
		started := time.Now()
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		c, e := t.stack.DialContext(ctx, "tcp", "10.77.0.2:9100")
		cancel()
		if e == nil {
			latency := time.Since(started).Seconds()
			c.SetReadDeadline(time.Now().Add(2 * time.Second))
			var data map[string]uint64
			if json.NewDecoder(io.LimitReader(c, 2048)).Decode(&data) == nil {
				fmt.Fprintf(w, "qlab_gateway_rtt_seconds{gateway=%q} %g\n", name, latency)
				for _, key := range []string{"cpu_ticks", "idle_ticks", "ram_used", "ram_total", "disk_free", "disk_total", "connections", "ssh_failed", "ssh_accepted", "firewall_drops", "https_up"} {
					if v, ok := data[key]; ok {
						fmt.Fprintf(w, "qlab_gateway_%s{gateway=%q} %d\n", key, name, v)
					}
				}
			} else {
				up = 0
			}
			c.Close()
		} else {
			up = 0
		}
		fmt.Fprintf(w, "qlab_gateway_up{gateway=%q} %d\n", name, up)
	}
}

// Only the fixed ACME TLS endpoint is forwarded via the VPS. Certificate
// validation, account keys and HTTP-01 challenges stay in the cluster.
func (s *edgeServer) dialACME(ctx context.Context, network, address string) (net.Conn, error) {
	if address != "acme-v02.api.letsencrypt.org:443" {
		return nil, errors.New("unexpected ACME endpoint")
	}
	s.mu.RLock()
	var stacks []*netstack.Net
	for _, t := range s.tunnels {
		stacks = append(stacks, t.stack)
	}
	s.mu.RUnlock()
	for _, stack := range stacks {
		sub, cancel := context.WithTimeout(ctx, 5*time.Second)
		c, e := stack.DialContext(sub, "tcp", "10.77.0.2:9443")
		cancel()
		if e == nil {
			return c, nil
		}
	}
	return nil, errors.New("ACME gateway unreachable")
}
func ServeGateway() error {
	name := os.Getenv("QLAB_GATEWAY")
	var peer Node
	raw, err := os.ReadFile("/run/qlab/peer")
	if err != nil || !endpoints.Name.MatchString(name) || json.Unmarshal(raw, &peer) != nil || !peer.Valid() {
		return errors.New("invalid pinned gateway")
	}
	root := os.Getenv("CREDENTIALS_DIRECTORY") + "/"
	key, err := os.ReadFile(root + "key")
	if err != nil || len(key) != 32 {
		return errors.New("missing gateway key")
	}
	roots := x509.NewCertPool()
	for _, file := range []string{"access-ca.crt", "apps-ca.crt"} {
		b, e := os.ReadFile(root + file)
		if e != nil || !roots.AppendCertsFromPEM(b) {
			return errors.New("invalid CA")
		}
	}
	ip, err := os.ReadFile(root + "traefik")
	if err != nil || net.ParseIP(string(ip)) == nil {
		return errors.New("invalid ingress")
	}
	s := &edgeServer{domain: os.Getenv("QLAB_DOMAIN"), key: key, tunnels: map[string]*edgeTunnel{}}
	s.proxy = &httputil.ReverseProxy{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 6 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(string(ip), "443"))
	}, ResponseHeaderTimeout: 60 * time.Second, IdleConnTimeout: 90 * time.Second}, Rewrite: func(p *httputil.ProxyRequest) {
		p.Out.URL.Scheme = "https"
		p.Out.URL.Host = p.In.Host
		p.Out.Host = p.In.Host
		for h := range p.Out.Header {
			if strings.HasPrefix(strings.ToLower(h), "x-forwarded-") || strings.HasPrefix(strings.ToLower(h), "remote-") || strings.EqualFold(h, "X-Real-IP") {
				p.Out.Header.Del(h)
			}
		}
		p.SetXForwarded()
	}}
	s.proxy.ModifyResponse = func(res *http.Response) error {
		if res.Request.URL.Host == "auth."+s.domain && res.Request.URL.Path == "/api/firstfactor" && res.StatusCode >= 400 {
			s.audit.failed.Add(1)
		}
		return nil
	}
	go s.accountURI()
	s.certs = &autocert.Manager{Prompt: autocert.AcceptTOS, Cache: autocert.DirCache("/cache"), HostPolicy: func(ctx context.Context, host string) error {
		tbl := s.table.Load()
		if tbl != nil && time.Now().Before(tbl.expires) {
			if _, ok := tbl.routes[host]; ok {
				return nil
			}
		}
		return errors.New("unregistered domain")
	}, Client: &acme.Client{HTTPClient: &http.Client{Transport: &http.Transport{DialContext: s.dialACME, TLSHandshakeTimeout: 10 * time.Second}, Timeout: 30 * time.Second}}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", s.metrics)
	mux.HandleFunc("GET /ready", func(w http.ResponseWriter, r *http.Request) {
		if !s.ready() {
			w.WriteHeader(503)
		}
	})
	go func() {
		for {
			if err := s.refreshPeer(name, peer); err != nil {
				fmt.Fprintln(os.Stderr, err)
			}
			time.Sleep(4 * time.Second)
		}
	}()
	return (&http.Server{Addr: ":9103", Handler: mux, ReadHeaderTimeout: 5 * time.Second}).ListenAndServe()
}

func (s *edgeServer) refreshPeer(name string, pinned Node) error {
	var snap Snapshot
	b, err := os.ReadFile("/run/policy/snapshot")
	if err != nil || json.Unmarshal(b, &snap) != nil || !snap.Until.After(time.Now()) || snap.Until.After(time.Now().Add(3*time.Minute)) {
		return errors.New("waiting for current gateway policy")
	}
	n := snap.Nodes[name]
	if n.Endpoint != pinned.Endpoint || n.PublicKey != pinned.PublicKey {
		n = Node{}
	}
	s.mu.Lock()
	t := s.tunnels[name]
	if t != nil && t.node != n {
		delete(s.tunnels, name)
		s.table.Store(nil)
	}
	s.mu.Unlock()
	if t != nil && t.node != n {
		t.close()
		t = nil
	}
	if n.Enabled && t == nil {
		t, err = s.start(name, n)
		if err != nil {
			return err
		}
		s.mu.Lock()
		s.tunnels[name] = t
		s.mu.Unlock()
	}
	if !n.Enabled {
		snap.Routes = nil
	}
	s.observePolicy(n, snap.Routes)
	s.table.Store(&edgeTable{snap.Routes, snap.Until})
	return nil
}
