package manifests

func Policy(name string, labels M, ingress, egress []M) M {
	return Object("networking.k8s.io/v1", "NetworkPolicy", SelfNS, name, M{"podSelector": M{"matchLabels": labels}, "policyTypes": []string{"Ingress", "Egress"}, "ingress": ingress, "egress": egress})
}
func Peer(ns, key, value string) M {
	return M{"namespaceSelector": M{"matchLabels": M{"kubernetes.io/metadata.name": ns}}, "podSelector": M{"matchLabels": M{key: value}}}
}
func FromTraefik(port int) M {
	return M{"from": []M{Peer("kube-system", "app.kubernetes.io/name", "traefik")}, "ports": []M{{"port": port}}}
}
func ToTraefik() M {
	return M{"to": []M{Peer("kube-system", "app.kubernetes.io/name", "traefik")}, "ports": []M{{"port": 8443}, {"port": 443}}}
}
func ToDNS() M {
	return M{"to": []M{Peer("kube-system", "k8s-app", "kube-dns")}, "ports": []M{{"port": 53, "protocol": "UDP"}, {"port": 53, "protocol": "TCP"}}}
}
