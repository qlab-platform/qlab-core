package gitops

import "github.com/qlab-platform/qlab-core/internal/observability/grafana"

func GrafanaSync() error {
	a, tenants, err := watcherAPI("reader")
	if err != nil {
		return err
	}
	return grafana.Sync(grafana.DirectorySource{Global: a.globalUsers, ReadUsers: a.mainUsers}, tenants, heartbeat)
}
