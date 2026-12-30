package main

import (
	"github.com/qlab-platform/qlab-core/internal/observability/collector"

	"fmt"

	"github.com/qlab-platform/qlab-core/internal/access"
	"github.com/qlab-platform/qlab-core/internal/gateway"
	"github.com/qlab-platform/qlab-core/internal/gitops"
	"github.com/qlab-platform/qlab-core/internal/notifications"
	"github.com/qlab-platform/qlab-core/internal/workloads/publication"
)

func workerCommand(args []string) func() error {
	if len(args) == 2 {
		switch args[0] {
		case "tenant-metrics":
			return func() error { return collector.ServeMetrics(args[1]) }
		case "publication-auth":
			return func() error { return publication.Serve(args[1]) }
		}
	}
	if len(args) != 1 {
		return nil
	}
	switch args[0] {
	case "version":
		return func() error { fmt.Println(buildVersion()); return nil }
	case "notify-security":
		return notifications.NotifySecurity
	case "control-gateway":
		return gitops.ControlEdge
	case "serve-gateway":
		return gateway.ServeGateway
	case "grafana-sync":
		return gitops.GrafanaSync
	case "worker-ready":
		return gitops.WorkerReady
	case "serve-envs":
		return gitops.ServeEnvs
	case "sync-secrets":
		return gitops.SyncSecrets
	case "watch-access":
		return gitops.Watch
	case "generate-gitops":
		return gitops.Generate
	case "hash-password":
		return access.HashPassword
	}
	return nil
}
