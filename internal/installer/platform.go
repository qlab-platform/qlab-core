package installer

import (
	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/manifests"
	"github.com/qlab-platform/qlab-core/internal/networking"
)

// Platform binds one installation session to the configured Git and Argo endpoints.
type Platform interface {
	Connect() error
	Repositories(extra string) ([]string, error)
	Applications() error
	Tenant(string) error
	WaitSync(string) error
	Services(manifests.Applier, []string) error
	MarkEnabled() error
}

func Install(p Platform, extra string) error {
	return Run(func(session *Session) error {
		for _, ns := range []string{"qlab-auth", "qlab-git", "qlab-infra", "qlab-system"} {
			if err := kubecli.Apply(networking.SystemIngress(ns)); err != nil {
				return err
			}
		}

		return configure(p, extra, session)
	})
}

func configure(p Platform, extra string, resources manifests.Applier) error {
	if err := p.Connect(); err != nil {
		return err
	}
	names, err := p.Repositories(extra)
	if err != nil {
		return err
	}
	if err = p.Applications(); err != nil {
		return err
	}
	for _, name := range names {
		if err = p.Tenant(name); err != nil {
			return err
		}
	}
	for _, tenant := range names {
		for _, part := range []string{"deployments", "publications", "resources", "network"} {
			if err = p.WaitSync("qlab-" + part + "-" + tenant); err != nil {
				return err
			}
		}
	}
	if err = p.WaitSync("qlab-users"); err != nil {
		return err
	}

	if err = p.Services(resources, names); err != nil {
		return err
	}
	return p.MarkEnabled()
}
