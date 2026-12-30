package gateway

import (
	core "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/manifests"
)

type M = map[string]any

const selfNS = manifests.SelfNS
const RouteMap = "qlab-edge-routes"

func DeployPeer(resources manifests.Applier, image, domain, app, id string, n Node, data map[string][]byte) error {
	c := M{"name": app, "image": image, "imagePullPolicy": "Never", "command": []string{"/opt/qlab/gitops", "serve-gateway"}, "env": []M{{"name": "QLAB_GATEWAY", "value": id}, {"name": "QLAB_DOMAIN", "value": domain}, {"name": "SSL_CERT_FILE", "value": "/run/qlab/roots"}, {"name": "CREDENTIALS_DIRECTORY", "value": "/run/qlab"}}, "securityContext": manifests.Hardened(), "resources": manifests.Resources("384Mi"),
		"volumeMounts":   []M{{"name": "credentials", "mountPath": "/run/qlab", "readOnly": true}, {"name": "cache", "mountPath": "/cache"}, {"name": "policy", "mountPath": "/run/policy", "readOnly": true}},
		"readinessProbe": M{"httpGet": M{"path": "/ready", "port": 9103}, "periodSeconds": 5}}
	volumes := []M{{"name": "policy", "configMap": M{"name": RouteMap}}, {"name": "credentials", "secret": M{"secretName": app, "defaultMode": 0440}}, {"name": "cache", "persistentVolumeClaim": M{"claimName": app}}}
	ingress := []manifests.IngressRule{{From: []manifests.NetworkPeer{manifests.LocalApp("prom-qlab")}, Ports: manifests.Ports(9103)}}
	udp := core.ProtocolUDP
	tunnel := manifests.To(manifests.NetworkPeer{IPBlock: &netv1.IPBlock{CIDR: n.Endpoint + "/32"}}, 51820)
	tunnel.Ports[0].Protocol = &udp
	policy := manifests.Policy(app, app, ingress, []manifests.EgressRule{manifests.ToTraefik(), tunnel})
	if err := manifests.ApplyAll(resources, policy, manifests.PVC(app), manifests.Service(app, 9103), M{"apiVersion": "v1", "kind": "Secret", "metadata": manifests.Meta(app), "data": data}, manifests.Deployment(app, 65532, []M{c}, volumes, nil, data)); err != nil {
		return err
	}
	_, err := kubecli.Run(nil, "-n", selfNS, "rollout", "status", "deployment/"+app, "--timeout=2m")
	return err
}
