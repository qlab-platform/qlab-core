package environments

import (
	"github.com/qlab-platform/qlab-core/internal/clients/forgejo"
	"github.com/qlab-platform/qlab-core/internal/workloads/endpoints"

	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"

	metaclient "k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"
)

type SecretController struct {
	snapshot func(string) (string, forgejo.Tree, error)
	blob     func(string, forgejo.Entry) ([]byte, error)
	client   kubernetes.Interface
	metadata metaclient.Interface
}

func NewSecretController(snapshot func(string) (string, forgejo.Tree, error), blob func(string, forgejo.Entry) ([]byte, error)) (*SecretController, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, err
	}
	cfg.Timeout = 15 * time.Second
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	meta, err := metaclient.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &SecretController{snapshot, blob, client, meta}, nil
}

// Fetch only metadata for managed secrets. Argo only knows the names derived
// from ciphertext. Never replace an existing secret or log its contents.
func (c *SecretController) Sync(tenant string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	_, files, err := c.snapshot(tenant)
	if err != nil {
		return err
	}
	ns := "tenant-" + tenant
	list, err := c.metadata.Resource(schema.GroupVersionResource{Version: "v1", Resource: "secrets"}).Namespace(ns).List(ctx, metav1.ListOptions{LabelSelector: "qlab-env=managed"})
	if err != nil {
		return err
	}
	stale := map[string]metav1.ObjectMeta{}
	for _, item := range list.Items {
		if strings.HasPrefix(item.Name, "env-") && item.Labels["qlab-env"] == "managed" {
			stale[item.Name] = item.ObjectMeta
		}
	}
	for path, f := range files {
		if !strings.HasPrefix(path, "secrets/") {
			continue
		}
		app := strings.TrimSuffix(strings.TrimPrefix(path, "secrets/"), ".yaml")
		if !endpoints.Name.MatchString(app) || path != "secrets/"+app+".yaml" || files["apps/"+app+".yaml"].SHA == "" {
			return errors.New("unknown secret target")
		}
		raw, err := c.blob("/repos/"+tenant+"/deployments", f)
		if err != nil {
			return err
		}
		name := SecretName(app, raw)
		if _, ok := stale[name]; ok {
			delete(stale, name)
			continue
		}
		v, err := Unseal(tenant, app, raw)
		if err != nil {
			return err
		}
		immutable := true
		secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: map[string]string{"qlab-env": "managed"}}, Immutable: &immutable, Type: corev1.SecretTypeOpaque, StringData: v}
		if _, err = c.client.CoreV1().Secrets(ns).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
			return fmt.Errorf("create %s: %s", name, apierrors.ReasonForError(err))
		}
	}
	if len(stale) == 0 {
		return nil
	}
	return collectSecrets(ctx, c.client, ns, stale)
}

func collectSecrets(ctx context.Context, client kubernetes.Interface, ns string, stale map[string]metav1.ObjectMeta) error {
	keep := func(spec corev1.PodSpec) {
		for _, container := range append(spec.Containers, spec.InitContainers...) {
			for _, ref := range container.EnvFrom {
				if ref.SecretRef != nil {
					delete(stale, ref.SecretRef.Name)
				}
			}
			for _, env := range container.Env {
				if env.ValueFrom != nil && env.ValueFrom.SecretKeyRef != nil {
					delete(stale, env.ValueFrom.SecretKeyRef.Name)
				}
			}
		}
		for _, v := range spec.Volumes {
			if v.Secret != nil {
				delete(stale, v.Secret.SecretName)
			}
		}
	}
	deps, err := client.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return err
	}
	for _, d := range deps.Items {
		keep(d.Spec.Template.Spec)
	}
	pods, err := client.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return err
	}
	for _, p := range pods.Items {
		keep(p.Spec)
	}
	for name, obj := range stale {
		if obj.UID == "" || obj.ResourceVersion == "" {
			return errors.New("missing secret identity")
		}
		opts := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &obj.UID, ResourceVersion: &obj.ResourceVersion}}
		if err = client.CoreV1().Secrets(ns).Delete(ctx, name, opts); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}
