package web

import (
	"crypto/tls"

	"github.com/qlab-platform/qlab-core/internal/environments"
	"github.com/qlab-platform/qlab-core/internal/identity"

	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

//go:embed env.html
var envHTML []byte

type Server struct {
	GitURL, Host, Auth string
	Handle             func(string, Edit) (map[string]any, error)
}
type Edit struct {
	Tenant, App, Revision, Mode, Action, Deployment string
	Variables, Secrets                              environments.Variables
	PR                                              int
	Base                                            string
}

func (s Server) login(w http.ResponseWriter, r *http.Request) string {
	req, _ := http.NewRequestWithContext(r.Context(), "GET", s.Auth, nil)
	req.Header.Set("Cookie", r.Header.Get("Cookie"))
	req.Header.Set("X-Forwarded-Host", s.Host)
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-Uri", "/")
	req.Header.Set("X-Forwarded-Method", "GET")
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	req.Header.Set("X-Forwarded-For", ip)
	req.Header.Set("Accept", "text/html")
	client := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		http.Error(w, "SSO unavailable", 503)
		return ""
	}
	defer res.Body.Close()
	user := res.Header.Get("Remote-User")
	if res.StatusCode == 200 && identity.Login.MatchString(user) {
		return user
	}
	if r.Method == "GET" && res.StatusCode >= 300 && res.StatusCode < 400 {
		location := res.Header.Get("Location")
		if strings.HasPrefix(location, "https://auth."+strings.TrimPrefix(s.GitURL, "https://git.")+"/") {
			http.Redirect(w, r, location, 302)
			return ""
		}
	}
	http.Error(w, "Sign in again", 401)
	return ""
}

func (s Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	if r.Method == "GET" && r.URL.Path == "/healthz" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Host != s.Host {
		http.Error(w, "Invalid host", 403)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/ui.js" {
		w.Header().Set("Content-Type", "text/javascript")
		w.Write(envJS)
		return
	}
	if r.Method == "POST" && (r.Header.Get("Origin") != "https://"+s.Host || r.Header.Get("Content-Type") != "application/json") {
		http.Error(w, "Invalid origin", 403)
		return
	}
	user := s.login(w, r)
	if user == "" {
		return
	}
	if r.Method == "GET" && r.URL.Path == "/" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(envHTML)
		return
	}
	if r.Method != "POST" || r.URL.Path != "/api" {
		http.NotFound(w, r)
		return
	}
	var in Edit
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil {
		http.Error(w, "Invalid request", 400)
		return
	}
	result, err := s.Handle(user, in)
	if err != nil {
		if errors.Is(err, ErrDenied) {
			http.Error(w, "Нет доступа к этому разделу", 403)
			return
		}
		if errors.Is(err, ErrConflict) {
			http.Error(w, "PR или main изменился. Обновите страницу и проверьте изменения заново.", 409)
			return
		}
		if errors.Is(err, ErrInvalid) {
			http.Error(w, err.Error(), 422)
			return
		}
		fmt.Fprintln(os.Stderr, "env request", in.Action, err)
		http.Error(w, "Ошибка Git или SOPS. Проверьте конфигурацию.", 502)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

//go:embed env.js
var envJS []byte
var ErrDenied = errors.New("access denied")
var ErrConflict = errors.New("stale revision")
var ErrInvalid = errors.New("Проверьте данные")

func (handler Server) Serve(d string) error {
	srv := http.Server{Addr: ":8444", Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 30 * time.Second, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13}}
	return srv.ListenAndServeTLS(d+"/env.crt", d+"/env.key")
}
