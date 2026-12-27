package gitops

import "github.com/qlab-platform/qlab-core/internal/observability"

func GrafanaSync() error {
	a, tenants, err := watcherAPI("reader")
	if err != nil {
		return err
	}
	return observability.Sync(observability.DirectorySource{Global: a.globalUsers, ReadUsers: a.mainUsers}, tenants, heartbeat)
}
