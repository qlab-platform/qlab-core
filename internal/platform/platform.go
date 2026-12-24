package platform

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	kubeconfig = "/etc/rancher/k3s/k3s.yaml"
	system     = "qlab-system"
	infra      = "qlab-infra"
	db         = "qlab-pg"
	secret     = "qlab-pg-app"
)

var clusters = schema.GroupVersionResource{Group: "postgresql.cnpg.io", Version: "v1", Resource: "clusters"}

func manifest() *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "postgresql.cnpg.io/v1", "kind": "Cluster",
		"metadata": map[string]any{"name": db, "namespace": infra},
		"spec": map[string]any{
			"instances": int64(1),
			"storage":   map[string]any{"storageClass": "local-path", "size": "5Gi"},
			"bootstrap": map[string]any{"initdb": map[string]any{"database": "qlab", "owner": "qlab", "secret": map[string]any{"name": secret}}},
		},
	}}
}

// Reconcile checks prerequisites in dependency order. A read-only pass
// short-circuits when the next API is not yet available.
func Reconcile(apply bool) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	cfg, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		return false, err
	}
	cfg.Timeout = 15 * time.Second
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return false, err
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return false, err
	}
	ns := client.CoreV1().Namespaces()
	for _, name := range []string{system, infra} {
		obj, err := ns.Get(ctx, name, meta.GetOptions{})
		if apierrors.IsNotFound(err) {
			if !apply {
				return true, nil
			}
			obj, err = ns.Create(ctx, &v1.Namespace{ObjectMeta: meta.ObjectMeta{Name: name}}, meta.CreateOptions{})
		}
		if err != nil {
			return false, err
		}
		if obj.DeletionTimestamp != nil {
			return false, fmt.Errorf("%s terminating", name)
		}
	}
	pending, err := ensureOperator(ctx, apply)
	if err != nil || pending && !apply {
		return pending, err
	}
	check := func(ctx context.Context) (bool, error) {
		dep, err := client.AppsV1().Deployments(system).Get(ctx, operator, meta.GetOptions{})
		if err != nil {
			return false, err
		}
		return dep.Status.AvailableReplicas > 0, nil
	}
	if !apply {
		if ok, err := check(ctx); !ok || err != nil {
			return !ok, err
		}
	} else if err := wait.PollUntilContextTimeout(ctx, 3*time.Second, 3*time.Minute, true, check); err != nil {
		return false, fmt.Errorf("operator readiness: %w", err)
	}
	return reconcileDB(ctx, client, dyn.Resource(clusters).Namespace(infra), apply)
}

func reconcileDB(ctx context.Context, client kubernetes.Interface, api dynamic.ResourceInterface, apply bool) (bool, error) {
	cluster, err := api.Get(ctx, db, meta.GetOptions{})
	missing := apierrors.IsNotFound(err)
	if err != nil && !missing {
		return false, err
	}
	if !missing {
		for _, path := range [][]string{{"bootstrap", "initdb", "secret", "name"}, {"bootstrap", "initdb", "database"}, {"bootstrap", "initdb", "owner"}, {"storage", "storageClass"}, {"storage", "size"}, {"instances"}} {
			fields := append([]string{"spec"}, path...)
			got, _, _ := unstructured.NestedFieldNoCopy(cluster.Object, fields...)
			want, _, _ := unstructured.NestedFieldNoCopy(manifest().Object, fields...)
			if got != want {
				return false, fmt.Errorf("existing %s has incompatible %v", db, fields)
			}
		}
	}
	secrets := client.CoreV1().Secrets(infra)
	s, err := secrets.Get(ctx, secret, meta.GetOptions{})
	if apierrors.IsNotFound(err) {
		if !missing {
			return false, fmt.Errorf("restore missing %s from backup before continuing", secret)
		}
		if !apply {
			return true, nil
		}
		s, err = secrets.Create(ctx, &v1.Secret{
			ObjectMeta: meta.ObjectMeta{Name: secret}, Type: v1.SecretTypeBasicAuth,
			Data: map[string][]byte{"username": []byte("qlab"), "password": []byte(rand.Text())},
		}, meta.CreateOptions{})
	}
	if err != nil {
		return false, err
	}
	if s.Type != v1.SecretTypeBasicAuth || string(s.Data["username"]) != "qlab" || len(s.Data["password"]) == 0 {
		return false, fmt.Errorf("invalid %s", secret)
	}
	if missing {
		if !apply {
			return true, nil
		}
		if _, err = api.Create(ctx, manifest(), meta.CreateOptions{}); err != nil {
			return false, err
		}
	}
	ready := func(ctx context.Context) (bool, error) {
		c, err := api.Get(ctx, db, meta.GetOptions{})
		if err != nil {
			return false, err
		}
		conditions, _, _ := unstructured.NestedSlice(c.Object, "status", "conditions")
		for _, item := range conditions {
			cond, _ := item.(map[string]any)
			if cond["type"] == "Ready" && cond["status"] == "True" {
				return true, nil
			}
		}
		return false, nil
	}
	if !apply {
		ok, err := ready(ctx)
		return !ok, err
	}
	err = wait.PollUntilContextTimeout(ctx, 5*time.Second, 10*time.Minute, true, ready)
	if err != nil {
		return false, fmt.Errorf("waiting for %s: %w", db, err)
	}
	return missing, nil
}
