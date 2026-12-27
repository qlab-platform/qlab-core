package cli

import (
	"errors"

	"github.com/qlab-platform/qlab-core/internal/access"
)

const usage = "usage: qlab version | status | update FILE | bootstrap security status|apply or bootstrap install|access DOMAIN [users.yaml] or bootstrap plan|apply|check [--config qlab.yaml] or bootstrap hash-password | gitops | actions-test TENANT RUNNER | prepare-cilium | tenant NAME"

// Command describes a privileged host operation. Workers are dispatched
// separately because they run without host privileges inside Kubernetes.
type Command struct {
	Action                string
	Args                  []string
	Domain, Users, Config string
}

func Parse(args []string) (Command, error) {
	invalid := errors.New(usage)
	if len(args) == 0 {
		return Command{}, invalid
	}
	c := Command{Action: args[0], Args: args[1:]}
	n := len(c.Args)
	switch c.Action {
	case "status", "_update", "prepare-cilium", "gitops":
		if n != 0 {
			return Command{}, invalid
		}
	case "install", "access":
		if n < 1 || n > 2 {
			return Command{}, invalid
		}
		c.Domain = c.Args[0]
		if err := access.ValidateDomain(c.Domain); err != nil {
			return Command{}, err
		}
		if n == 2 {
			c.Users = c.Args[1]
		}
	case "update", "tenant":
		if n != 1 {
			return Command{}, invalid
		}
	case "actions-test":
		if n != 2 {
			return Command{}, invalid
		}
	case "security":
		if n != 1 || (c.Args[0] != "status" && c.Args[0] != "apply") {
			return Command{}, invalid
		}
	case "gateway", "install-gateway":
	// The gateway subcommands validate their own flags.
	case "plan", "apply", "check":
		if n == 2 && c.Args[0] == "--config" {
			c.Config = c.Args[1]
		} else if n != 0 {
			return Command{}, invalid
		}
	default:
		return Command{}, invalid
	}
	return c, nil
}
