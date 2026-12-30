package installer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"strings"
	"time"

	"github.com/qlab-platform/qlab-core/internal/clients/kubecli"
	"github.com/qlab-platform/qlab-core/internal/state"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/clientcmd"
)

type M = map[string]any

const selfNS = "qlab-self"
const ownerKey = "qlab.io/managed-by"
const ownerValue = "qlab-installer"
const inventoryFile = "/etc/qlab/gitops/self-inventory.json"

// Only stateless, namespaced objects are eligible. Never prune credentials,
// configuration, claims, tenant resources or cluster-scoped objects.
var selfKinds = map[string]schema.GroupVersionResource{
	"Deployment":          {Group: "apps", Version: "v1", Resource: "deployments"},
	"Service":             {Version: "v1", Resource: "services"},
	"ServiceAccount":      {Version: "v1", Resource: "serviceaccounts"},
	"Ingress":             {Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"},
	"NetworkPolicy":       {Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"},
	"CiliumNetworkPolicy": {Group: "cilium.io", Version: "v2", Resource: "ciliumnetworkpolicies"},
	"ServersTransport":    {Group: "traefik.io", Version: "v1alpha1", Resource: "serverstransports"},
	"Role":                {Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "roles"},
	"RoleBinding":         {Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "rolebindings"},
}

type Session struct {
	client            dynamic.Interface
	previous, current map[string]types.UID
}

// Only the serialized CLI installation enters this scope. Standalone gateway
// commands and worker loops must never prune a partial set of manifests.
func Run(install func(*Session) error) error {
	cfg, err := clientcmd.BuildConfigFromFlags("", "/etc/rancher/k3s/k3s.yaml")
	if err != nil {
		return err
	}
	cfg.Timeout = 20 * time.Second
	client, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return err
	}
	inv := &Session{client: client, current: map[string]types.UID{}}
	raw, err := os.ReadFile(inventoryFile)
	if err == nil {
		if err = json.Unmarshal(raw, &inv.previous); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err = install(inv); err != nil {
		return err
	}
	if err := inv.waitReady(); err != nil {
		return err
	}
	if err := inv.pruneObsolete(); err != nil {
		return err
	}
	return inv.commit()
}

func (in *Session) resource(kind string) dynamic.ResourceInterface {
	return in.client.Resource(selfKinds[kind]).Namespace(selfNS)
}

func managed(o *unstructured.Unstructured) bool {
	if len(o.GetOwnerReferences()) != 0 || o.GetDeletionTimestamp() != nil {
		return false
	}
	for _, f := range o.GetManagedFields() {
		if f.Manager == "qlab-gitops" && f.Operation == metav1.ManagedFieldsOperationApply {
			return true
		}
	}
	return false
}

func (in *Session) reconcile(obj M, kind, name string) error {
	key := kind + "/" + name
	api := in.resource(kind)
	ctx := context.Background()
	old, err := api.Get(ctx, name, metav1.GetOptions{})
	created := apierrors.IsNotFound(err)
	if err != nil && !created {
		return err
	}
	obj = maps.Clone(obj)
	meta := maps.Clone(obj["metadata"].(M))
	obj["metadata"] = meta
	labels, _ := meta["labels"].(M)
	labels = maps.Clone(labels)
	if labels == nil {
		labels = M{}
	}
	meta["labels"] = labels
	labels[ownerKey] = ownerValue
	if !created {
		prior, known := in.previous[key]
		tag := old.GetLabels()[ownerKey]
		if !managed(old) || known && (old.GetUID() != prior || tag != ownerValue) || tag != "" && tag != ownerValue {
			return fmt.Errorf("refusing to adopt %s in %s", key, selfNS)
		}
		meta["uid"] = old.GetUID()
	}
	data, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	applied, err := api.Patch(ctx, name, types.ApplyPatchType, data, metav1.PatchOptions{FieldManager: "qlab-gitops"})
	if err != nil {
		return fmt.Errorf("apply %s: %w", key, err)
	}
	in.current[key] = applied.GetUID()
	if kind == "Deployment" {
		state := "unchanged"
		if created {
			state = "created"
		} else if old.GetGeneration() != applied.GetGeneration() {
			state = "updated"
		}
		fmt.Printf("%-32s %s\n", name, state)
	}
	return nil
}

func (in *Session) prune(key string, uid types.UID) error {
	kind, name, ok := strings.Cut(key, "/")
	if _, allowed := selfKinds[kind]; !allowed || !ok || len(validation.IsDNS1123Subdomain(name)) != 0 || uid == "" {
		return fmt.Errorf("invalid inventory entry %q", key)
	}
	api := in.resource(kind)
	ctx := context.Background()
	obj, err := api.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if obj.GetUID() != uid || obj.GetLabels()[ownerKey] != ownerValue || !managed(obj) {
		return fmt.Errorf("ownership changed for %s; refusing deletion", key)
	}
	rv := obj.GetResourceVersion()
	err = api.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &rv}})
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	fmt.Println("removed", key)
	return nil
}

func (in *Session) waitReady() error {
	if len(in.current) == 0 {
		return errors.New("empty qlab-self inventory")
	}
	for key := range in.current {
		if strings.HasPrefix(key, "Deployment/") {
			if _, err := kubecli.Run(nil, "-n", selfNS, "rollout", "status", key, "--timeout=3m"); err != nil {
				return fmt.Errorf("%s not ready: %w", key, err)
			}
		}
	}
	return nil
}
func (in *Session) pruneObsolete() error {
	for key, uid := range in.previous {
		if _, keep := in.current[key]; !keep {
			if err := in.prune(key, uid); err != nil {
				return err
			}
		}
	}
	return nil
}
func (in *Session) commit() error {
	b, err := json.Marshal(in.current)
	if err != nil {
		return err
	}
	return state.Save(inventoryFile, b)
}
func (in *Session) Apply(obj any) error {
	if m, ok := obj.(M); ok {
		meta, _ := m["metadata"].(M)
		kind, _ := m["kind"].(string)
		name, _ := meta["name"].(string)
		if gvr, tracked := selfKinds[kind]; tracked && meta["namespace"] == selfNS {
			if m["apiVersion"] != gvr.GroupVersion().String() || name == "" {
				return fmt.Errorf("invalid managed %s manifest", kind)
			}
			return in.reconcile(m, kind, name)
		}
	}
	return kubecli.Apply(obj)
}
