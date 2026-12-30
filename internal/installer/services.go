package installer

import "fmt"

// Services runs within the inventory session. A failed stage must prevent pruning.
type Services struct {
	Editor, Workers, Gateway                                                func() error
	CheckGrafana, Prometheus, Logs, Notifications, Grafana, MonitoringReady func() error
}

// Component installs before the readiness barrier. A nil Ready means
// installation already checks readiness or creates no running workload.
type Component struct {
	Name    string
	Install func() error
	Ready   func() error
}

func (s Services) Run() error {
	if s.MonitoringReady == nil {
		return fmt.Errorf("missing monitoring readiness check")
	}
	return runComponents([]Component{
		{Name: "editor", Install: s.Editor},
		{Name: "workers", Install: s.Workers},
		{Name: "gateway", Install: s.Gateway},
		{Name: "Grafana OIDC", Install: s.CheckGrafana},
		{Name: "Prometheus", Install: s.Prometheus},
		{Name: "logs", Install: s.Logs},
		{Name: "notifications", Install: s.Notifications},
		{Name: "Grafana", Install: s.Grafana, Ready: s.MonitoringReady},
	})
}

func runComponents(components []Component) error {
	seen := map[string]bool{}
	for _, c := range components {
		if c.Name == "" || seen[c.Name] || c.Install == nil {
			return fmt.Errorf("invalid installation step %q", c.Name)
		}
		seen[c.Name] = true
	}
	for _, c := range components {
		if err := c.Install(); err != nil {
			return fmt.Errorf("%s: %w", c.Name, err)
		}
	}
	for _, c := range components {
		if c.Ready != nil {
			if err := c.Ready(); err != nil {
				return fmt.Errorf("%s readiness: %w", c.Name, err)
			}
		}
	}
	return nil
}
