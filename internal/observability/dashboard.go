package observability

import (
	"embed"
	"encoding/json"
)

//go:embed dashboards/*.json
var dashboards embed.FS

// Decode a fresh copy since Grafana provisioning may customize the result.
func dashboard(name string) M {
	raw, err := dashboards.ReadFile("dashboards/" + name + ".json")
	if err != nil {
		panic(err)
	}
	var d M
	if err = json.Unmarshal(raw, &d); err != nil {
		panic(err)
	}
	return d
}

func Overview(tenant string, private bool) M {
	if tenant == "qlab" {
		return dashboard("cluster")
	}
	name, prefix := "kubernetes", "Kubernetes · "
	if private {
		name, prefix = "workloads", "Pod · "
	}
	d := dashboard(name)
	d["title"] = prefix + tenant
	return d
}
func GatewayDashboard() M  { return dashboard("gateway") }
func SelfDashboard() M     { return dashboard("self") }
func SecurityDashboard() M { return dashboard("security") }
func HostDashboard() M     { return dashboard("host") }
