package gitops

import (
	"time"

	"github.com/qlab-platform/qlab-core/internal/environments"
)

func SyncSecrets() error {
	a, tenants, err := watcherAPI("reader")
	if err != nil {
		return err
	}
	c, err := environments.NewSecretController(a.snapshot, a.Blob)
	if err != nil {
		return err
	}
	return workerLoop("qlab-secrets", 20*time.Second, tenants, c.Sync)
}
