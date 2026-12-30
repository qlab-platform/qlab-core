package identity

import "slices"

// Grants never confer membership on an inactive user or across tenant boundaries.
func (d Directory) Can(user, tenant, role string, grants Grants) bool {
	if role == "access" {
		return d.Active(user, tenant+"-admins")
	}
	return d.Active(user, tenant) && slices.Contains(grants.Users[user].Roles, role)
}
func (d Directory) CanReview(user, tenant, kind string, read func(string) ([]byte, error)) (bool, error) {
	switch kind {
	case "access":
		return d.Can(user, tenant, kind, Grants{}), nil
	case "domains", "envs", "deployments", "publications", "network":
		if !d.Active(user, tenant) {
			return false, nil
		}
	default:
		return false, nil
	}
	raw, err := read(tenant + "/access")
	if err != nil {
		return false, err
	}
	g, err := ParseGrants(raw)
	if err != nil {
		return false, err
	}
	return d.Can(user, tenant, kind, g), nil
}

// MonitoringAccess separates the tenant overview from restricted workloads and logs.
type MonitoringAccess struct {
	Overview, Private, Edit bool
}

func (d Directory) Monitoring(user, tenant string, grants Grants) MonitoringAccess {
	account, ok := d.Users[user]
	if !ok || account.Disabled {
		return MonitoringAccess{}
	}
	if tenant == "qlab" {
		return MonitoringAccess{Overview: d.Active(user, "administrators")}
	}
	edit := d.Can(user, tenant, "grafana-admin", grants)
	return MonitoringAccess{Overview: true, Private: edit || d.Can(user, tenant, "grafana-read", grants), Edit: edit}
}
