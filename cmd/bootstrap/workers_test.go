package main

import (
	"strings"
	"testing"
)

func TestWorkerCommands(t *testing.T) {
	for _, input := range []string{"notify-security", "control-gateway", "serve-gateway", "grafana-sync", "worker-ready", "serve-envs", "sync-secrets", "tenant-metrics qlab", "watch-access", "publication-auth example.test", "generate-gitops", "hash-password", "version"} {
		args := strings.Fields(input)
		if workerCommand(args) == nil || workerCommand(append(args, "extra")) != nil {
			t.Error(input)
		}
	}
}
