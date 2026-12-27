package notifications

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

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
