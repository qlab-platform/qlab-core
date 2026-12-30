package workloads

import (
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"

	"errors"
	"regexp"

	"github.com/qlab-platform/qlab-core/internal/config"
	"github.com/qlab-platform/qlab-core/internal/manifests"
	"github.com/qlab-platform/qlab-core/internal/registry"
	"github.com/qlab-platform/qlab-core/internal/tenants"
	"github.com/qlab-platform/qlab-core/internal/workloads/endpoints"
	"gopkg.in/yaml.v3"
)

type M = map[string]any

var imageRef = regexp.MustCompile(`^[a-z0-9.-]+/[a-z0-9._/-]+(:[a-zA-Z0-9._-]+|@sha256:[a-f0-9]{64})$`)

type Deployment struct {
	Metrics, Health, Ready, Startup *Endpoint
	Image                           string
	Port                            int
	Replicas                        *int
	LegacyOwners                    yaml.Node `yaml:"owners"` // Read existing deployments during migration only.
	Resources                       tenants.Resources
}

func RenderDeployment(domain, tenant, name string, b []byte) ([]M, error) {
	if !endpoints.Name.MatchString(tenant) || !endpoints.Name.MatchString(name) {
		return nil, errors.New("invalid name")
	}
	ns := "tenant-" + tenant
	var cfg Deployment
	if config.Decode(b, &cfg) != nil || cfg.Replicas == nil || *cfg.Replicas < 0 || *cfg.Replicas > 3 || cfg.Port < 1 || cfg.Port > 65535 || !imageRef.MatchString(cfg.Image) {
		return nil, errors.New("expected registry/image:tag, port and replicas (0..3)")
	}
	res, err := cfg.Resources.Requirements(false)
	if err != nil {
		return nil, err
	}
	app := "app-" + name
	labels := map[string]string{"app": app}
	disabled, enabled, uid := false, true, int64(101)
	c := corev1.Container{Name: "app", Image: cfg.Image, Resources: res,
		Ports:           []corev1.ContainerPort{{Name: "http", ContainerPort: int32(cfg.Port)}},
		SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: &disabled, Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}},
	}
	pod := corev1.PodSpec{AutomountServiceAccountToken: &disabled, EnableServiceLinks: &disabled,
		SecurityContext: &corev1.PodSecurityContext{RunAsNonRoot: &enabled, RunAsUser: &uid, SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}}}
	local, err := registry.LocalImage(domain, tenant, cfg.Image)
	if err != nil {
		return nil, err
	}
	if local {
		c.ImagePullPolicy = corev1.PullAlways
		pod.ImagePullSecrets = []corev1.LocalObjectReference{{Name: registry.PullSecret}}
	}
	metadata := meta.ObjectMeta{Labels: labels}
	if err = cfg.endpoints(&c, &metadata); err != nil {
		return nil, err
	}
	pod.Containers = []corev1.Container{c}
	replicas := int32(*cfg.Replicas)
	deployment := appsv1.DeploymentSpec{Replicas: &replicas, Selector: &meta.LabelSelector{MatchLabels: labels}, Template: corev1.PodTemplateSpec{ObjectMeta: metadata, Spec: pod}}
	service := corev1.ServiceSpec{Selector: labels, Ports: []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromInt(cfg.Port)}}}
	// Keep the Git generator's unstructured output and leave strategy to Kubernetes.
	spec, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&deployment)
	if err != nil {
		return nil, err
	}
	delete(spec, "strategy")
	svc, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&service)
	if err != nil {
		return nil, err
	}
	return []M{manifests.Object("apps/v1", "Deployment", ns, app, spec), manifests.Object("v1", "Service", ns, app, svc)}, nil
}
