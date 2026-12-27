package notifications

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/manifests"
)

type M = map[string]any

const selfNS = manifests.SelfNS
const Name = "qlab-telegram"

var BotToken = regexp.MustCompile("^[0-9]+:[a-zA-Z0-9_-]+$")
var ChatID = regexp.MustCompile("^-?[0-9]+$")

type alertList struct {
	Status string
	Data   struct {
		Alerts []struct {
			State  string
			Labels map[string]string
		}
	}
}

func activeAlerts(list alertList) map[string]string {
	active := map[string]string{}
	for _, alert := range list.Data.Alerts {
		if alert.State != "firing" {
			continue
		}
		l := alert.Labels
		if l["alertname"] == "" {
			continue
		}
		fields := []string{l["severity"], l["alertname"]}
		for _, k := range []string{"gateway", "host", "app", "instance"} {
			if l[k] != "" {
				fields = append(fields, l[k])
			}
		}
		text := strings.Join(fields, " · ")
		active[text] = text
	}
	return active
}
func notifyOnce(client *http.Client, source, endpoint, chat string, sent map[string]string) error {
	resp, err := client.Get(source + "/api/v1/alerts")
	if err != nil {
		return errors.New("Prometheus unavailable")
	}
	defer resp.Body.Close()
	var list alertList
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&list) != nil || list.Status != "success" {
		return errors.New("invalid alert response")
	}
	current := activeAlerts(list)
	var lines []string
	for k, v := range current {
		if _, ok := sent[k]; !ok {
			lines = append(lines, "FIRING · "+v)
		}
	}
	for k, v := range sent {
		if _, ok := current[k]; !ok {
			lines = append(lines, "RESOLVED · "+v)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	sort.Strings(lines)
	text := "QLab\n" + strings.Join(lines, "\n")
	if len([]rune(text)) > 3800 {
		text = string([]rune(text)[:3800]) + "…"
	}
	response, err := client.PostForm(endpoint, url.Values{"chat_id": {chat}, "text": {text}})
	if err != nil {
		return errors.New("Telegram unavailable")
	}
	defer response.Body.Close()
	var result struct{ OK bool }
	if response.StatusCode != 200 || json.NewDecoder(io.LimitReader(response.Body, 128<<10)).Decode(&result) != nil || !result.OK {
		return errors.New("Telegram delivery failed")
	}
	clear(sent)
	for k, v := range current {
		sent[k] = v
	}
	return nil
}

func NotifySecurity() error {
	ip := os.Getenv("QLAB_PROM_IP")
	if net.ParseIP(ip) == nil {
		return errors.New("missing Prometheus address")
	}
	client := &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	sent := map[string]string{}
	last := ""
	for {
		token, _ := os.ReadFile("/run/notify/token")
		chat, _ := os.ReadFile("/run/notify/chat-id")
		t, id := strings.TrimSpace(string(token)), strings.TrimSpace(string(chat))
		if BotToken.MatchString(t) && ChatID.MatchString(id) {
			if last != id {
				clear(sent)
				last = id
			}
			if err := notifyOnce(client, "http://"+ip+":9090", "https://api.telegram.org/bot"+t+"/sendMessage", id, sent); err != nil {
				fmt.Fprintln(os.Stderr, err)
			}
		}
		time.Sleep(30 * time.Second)
	}
}
func Install(resources manifests.Applier, image string) error {
	b, err := kubecli.Run(nil, "-n", selfNS, "get", "svc", "prom-qlab", "-o", "jsonpath={.spec.clusterIP}")
	if err != nil {
		return err
	}
	roots, err := os.ReadFile("/etc/ssl/certs/ca-certificates.crt")
	if err != nil {
		return err
	}
	c := M{"name": Name, "image": image, "imagePullPolicy": "Never", "command": []string{"/opt/qlab/gitops", "notify-security"}, "securityContext": manifests.Hardened(), "resources": manifests.Resources("128Mi"),
		"env":          []M{{"name": "QLAB_PROM_IP", "value": string(b)}, {"name": "SSL_CERT_FILE", "value": "/trust/ca.crt"}},
		"volumeMounts": []M{{"name": "notify", "mountPath": "/run/notify", "readOnly": true}, {"name": "trust", "mountPath": "/trust", "readOnly": true}}}
	volumes := []M{{"name": "notify", "secret": M{"secretName": Name, "optional": true, "defaultMode": 0440}}, {"name": "trust", "configMap": M{"name": Name}}}
	policy := manifests.Object("cilium.io/v2", "CiliumNetworkPolicy", selfNS, Name, M{
		"endpointSelector": M{"matchLabels": M{"app": Name}}, "ingress": []M{}, "egress": []M{
			{"toEndpoints": []M{{"matchLabels": M{"app": "prom-qlab"}}}, "toPorts": []M{{"ports": []M{{"port": "9090", "protocol": "TCP"}}}}},
			{"toEndpoints": []M{{"matchLabels": M{"k8s:io.kubernetes.pod.namespace": "kube-system", "k8s:k8s-app": "kube-dns"}}}, "toPorts": []M{{"ports": []M{{"port": "53", "protocol": "ANY"}}, "rules": M{"dns": []M{{"matchName": "api.telegram.org"}}}}}},
			{"toFQDNs": []M{{"matchName": "api.telegram.org"}}, "toPorts": []M{{"ports": []M{{"port": "443", "protocol": "TCP"}}}}},
		}})
	return manifests.ApplyAll(resources, policy, M{"apiVersion": "v1", "kind": "ConfigMap", "metadata": manifests.Meta(Name), "data": M{"ca.crt": string(roots)}}, manifests.Deployment(Name, 65532, []M{c}, volumes, nil, roots))
}
