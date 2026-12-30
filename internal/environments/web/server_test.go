package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebRejectsForgedIdentity(t *testing.T) {
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Remote-User") != "" {
			t.Error("forwarded untrusted identity")
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer auth.Close()
	s := Server{Host: "envs.self.qlab.test", Auth: auth.URL}
	for _, same := range []bool{false, true} {
		r := httptest.NewRequest("POST", "https://"+s.Host+"/api", strings.NewReader("{}"))
		r.Header.Set("Remote-User", "administrator")
		r.Header.Set("Content-Type", "application/json")
		want := 403
		if same {
			r.Header.Set("Origin", "https://"+s.Host)
			want = 401
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(w.Code)
		}
	}
}
