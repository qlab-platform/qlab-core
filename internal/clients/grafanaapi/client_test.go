package grafanaapi

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOrganizationIsolation(t *testing.T) {
	c := Client{Org: 3, Password: "example", HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "qlab-local-root" || pass != "example" || r.Header.Get("X-Grafana-Org-Id") != "3" || r.URL.String() != "http://127.0.0.1:3000/api/search" {
			t.Fatal("incorrect org, auth or endpoint")
		}
		return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}}
	if err := c.Request("GET", "/search", nil, nil); err != NotFound {
		t.Fatal(err)
	}
}
