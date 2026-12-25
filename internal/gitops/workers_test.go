package gitops

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestWorkerIsolation(t *testing.T) {
	editor := map[string][]byte{"env.key": []byte("tls"), "env-web": []byte("writer"), "age-acme": []byte("age"), "owner": []byte("admin")}
	for _, name := range []string{secretWorker, accessWorker} {
		data := workerCredentials(name, editor, "reader")
		if data["env.key"] != nil || data["owner"] != nil || data["age-acme"] == nil {
			t.Fatal("unexpected credentials", name)
		}
		if (data["env-web"] != nil) != (name == accessWorker) || (data["reader"] != nil) != (name == secretWorker) {
			t.Fatal("wrong forgejo token", name)
		}
		dep := workerDeployment(name, "test", data)
		spec := dep["spec"].(M)
		pod := spec["template"].(M)["spec"].(M)
		if dep["metadata"].(M)["namespace"] != "qlab-self" || spec["strategy"].(M)["type"] != "Recreate" || pod["serviceAccountName"] != name || pod["automountServiceAccountToken"] != (name == secretWorker) {
			t.Fatal("wrong worker spec", name)
		}
		for _, v := range pod["volumes"].([]M) {
			if v["hostPath"] != nil {
				t.Fatal("unexpected host mount")
			}
		}
	}
	for _, r := range secretRoles("demo") {
		if r["metadata"].(M)["namespace"] != "tenant-demo" {
			t.Fatal("unexpected RBAC scope")
		}
	}
}

func TestManagedSecretCleanup(t *testing.T) {
	ctx := context.Background()
	ns := "tenant-acme"
	client := fake.NewSimpleClientset()
	refs := func(name string) corev1.PodSpec {
		return corev1.PodSpec{Containers: []corev1.Container{{EnvFrom: []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: name}}}}}}}
	}
	meta := metav1.ObjectMeta{Name: "hello", Namespace: ns}
	if _, err := client.CoreV1().Pods(ns).Create(ctx, &corev1.Pod{ObjectMeta: meta, Spec: refs("env-old")}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	dep := appsv1.Deployment{ObjectMeta: meta}
	dep.Spec.Template.Spec = refs("env-next")
	if _, err := client.AppsV1().Deployments(ns).Create(ctx, &dep, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	stale := map[string]metav1.ObjectMeta{}
	for _, name := range []string{"env-old", "env-next", "env-unused", "db"} {
		m := metav1.ObjectMeta{Name: name, Namespace: ns, UID: "sample", ResourceVersion: "1"}
		if _, err := client.CoreV1().Secrets(ns).Create(ctx, &corev1.Secret{ObjectMeta: m}, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		if name != "db" {
			stale[name] = m
		}
	}
	if err := collectSecrets(ctx, client, ns, stale); err != nil {
		t.Fatal(err)
	}
	remaining, err := client.CoreV1().Secrets(ns).List(ctx, metav1.ListOptions{})
	if err != nil || len(remaining.Items) != 3 {
		t.Fatal(err)
	}
	for _, s := range remaining.Items {
		if s.Name == "env-unused" {
			t.Fatal("old version not removed")
		}
	}
}
