package observability

import "testing"

func TestEmbeddedDashboards(t *testing.T) {
	for _, d := range []M{Overview("qlab", false), Overview("acme", false), Overview("acme", true), GatewayDashboard(), SelfDashboard(), SecurityDashboard(), HostDashboard()} {
		panels, _ := d["panels"].([]any)
		uid, _ := d["uid"].(string)
		if uid == "" || len(panels) == 0 {
			t.Fatalf("invalid dashboard %q", uid)
		}
	}
	if Overview("other", true)["title"] != "Pod · other" || Overview("acme", false)["title"] != "Kubernetes · acme" {
		t.Fatal("tenant title mismatch")
	}
}
