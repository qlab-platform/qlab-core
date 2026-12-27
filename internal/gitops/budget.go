package gitops

import (
	"os"

	"github.com/qlab-platform/qlab-core/internal/tenants"
)

func readBudget(root *os.Root, tenant string) (M, error) {
	raw, err := optionalFile(root, "resources/"+tenant+"/budgets.yaml", 4096)
	if err != nil {
		return nil, err
	}
	return tenants.ComputeQuota(tenant, raw)
}
