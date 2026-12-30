package installer

import "fmt"

// Services runs within the inventory session. A failed stage must prevent pruning.
type Services struct {
	Editor, Workers, Gateway                                                func() error
	CheckGrafana, Prometheus, Logs, Notifications, Grafana, MonitoringReady func() error
}

func (s Services) Run() error {
	steps := []struct {
		name string
		run  func() error
	}{
		{"editor", s.Editor}, {"workers", s.Workers}, {"gateway", s.Gateway},
		{"Grafana OIDC", s.CheckGrafana}, {"Prometheus", s.Prometheus}, {"logs", s.Logs},
		{"notifications", s.Notifications}, {"Grafana", s.Grafana}, {"monitoring readiness", s.MonitoringReady},
	}
	for _, step := range steps {
		if step.run == nil {
			return fmt.Errorf("missing installation step %s", step.name)
		}
	}
	for _, step := range steps {
		if err := step.run(); err != nil {
			return fmt.Errorf("%s: %w", step.name, err)
		}
	}
	return nil
}
