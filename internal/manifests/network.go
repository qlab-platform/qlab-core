package manifests

import (
	core "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

type IngressRule = netv1.NetworkPolicyIngressRule
type EgressRule = netv1.NetworkPolicyEgressRule
type NetworkPeer = netv1.NetworkPolicyPeer

// Keep the metadata envelope compatible with the installation inventory.
func Policy(name, app string, ingress []IngressRule, egress []EgressRule) M {
	spec := netv1.NetworkPolicySpec{
		PodSelector: *selector("app", app),
		PolicyTypes: []netv1.PolicyType{netv1.PolicyTypeIngress, netv1.PolicyTypeEgress},
		Ingress:     ingress, Egress: egress,
	}
	return M{"apiVersion": netv1.SchemeGroupVersion.String(), "kind": "NetworkPolicy", "metadata": Meta(name), "spec": spec}
}
func selector(key, value string) *meta.LabelSelector {
	return &meta.LabelSelector{MatchLabels: map[string]string{key: value}}
}
func Peer(ns, key, value string) NetworkPeer {
	return NetworkPeer{NamespaceSelector: selector("kubernetes.io/metadata.name", ns), PodSelector: selector(key, value)}
}
func LocalApp(app string) NetworkPeer { return NetworkPeer{PodSelector: selector("app", app)} }
func Ports(numbers ...int32) []netv1.NetworkPolicyPort {
	ports := make([]netv1.NetworkPolicyPort, 0, len(numbers))
	for _, n := range numbers {
		v := intstr.FromInt32(n)
		ports = append(ports, netv1.NetworkPolicyPort{Port: &v})
	}
	return ports
}
func To(peer NetworkPeer, ports ...int32) EgressRule {
	return EgressRule{To: []NetworkPeer{peer}, Ports: Ports(ports...)}
}
func traefik() NetworkPeer { return Peer("kube-system", "app.kubernetes.io/name", "traefik") }
func FromTraefik(port int32) IngressRule {
	return IngressRule{From: []NetworkPeer{traefik()}, Ports: Ports(port)}
}
func ToTraefik() EgressRule { return To(traefik(), 8443, 443) }
func ToDNS() EgressRule {
	udp, tcp := core.ProtocolUDP, core.ProtocolTCP
	rule := To(Peer("kube-system", "k8s-app", "kube-dns"), 53, 53)
	rule.Ports[0].Protocol = &udp
	rule.Ports[1].Protocol = &tcp
	return rule
}
