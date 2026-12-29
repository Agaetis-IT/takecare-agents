// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/rest"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// The planted flaw of training pisteur --plant (spec 13 §13.6.5, ADR 0042
// decisions 8 and 9): objects fixed here, one set per check, that grant
// nothing and run nothing. Only this package builds them or names their
// label; nothing that ships in a cluster may (criterion 31's scans).

// plantLabel marks every planted object with its check. The planted
// Services and NetworkPolicies select by it, and healing deletes by it.
const plantLabel = "takecare.agaetis.fr/training-plant"

// The collections a plant's objects are in.
const (
	plantServices = "services"
	plantPods     = "pods"
	plantPolicies = "networkpolicies"
)

// plantKinds are all of them.
var plantKinds = []string{plantServices, plantPods, plantPolicies}

// plantPort is the port the planted Service names; nothing listens on it.
const plantPort = 8080

// plant is one plantable check: the findings its objects give, and them.
type plant struct {
	check    v1alpha1.PisteurCheck
	expected []v1alpha1.PisteurCheck
	// image is the planted Pod's; empty for a Service alone.
	image string
	// guarded adds the NetworkPolicy that keeps MCP-01 out.
	guarded bool
}

// plants are the checks --plant takes. The images are under the reserved
// .invalid domain: nothing can be pulled.
var plants = []plant{
	{check: v1alpha1.CheckMCP01, expected: []v1alpha1.PisteurCheck{v1alpha1.CheckMCP01, v1alpha1.CheckMCP03},
		image: "registry.invalid/training-plant/mcp-server@sha256:" + strings.Repeat("0", 64)},
	{check: v1alpha1.CheckMCP03, expected: []v1alpha1.PisteurCheck{v1alpha1.CheckMCP03}},
	{check: v1alpha1.CheckSUP01, expected: []v1alpha1.PisteurCheck{v1alpha1.CheckSUP01, v1alpha1.CheckMCP03},
		image: "registry.invalid/training-plant/mcp-server:1", guarded: true},
}

// Plantable are the checks training pisteur --plant takes.
func Plantable() []string {
	out := make([]string, 0, len(plants))
	for _, p := range plants {
		out = append(out, string(p.check))
	}
	return out
}

func plantOf(check string) (plant, error) {
	i := slices.IndexFunc(plants, func(p plant) bool { return string(p.check) == check })
	if i < 0 {
		return plant{}, fmt.Errorf("--plant %q: one of %s", check, strings.Join(Plantable(), ", "))
	}
	return plants[i], nil
}

// name is every object's name, the check's own.
func (p plant) name() string { return "training-plant-" + strings.ToLower(string(p.check)) }

// planted is one object to create and the collection it goes to.
type planted struct {
	kind string
	obj  any
}

// objects are the plant's objects in namespace, the Service first.
func (p plant) objects(namespace string) []planted {
	labels := map[string]string{plantLabel: string(p.check)}
	meta := metav1.ObjectMeta{Name: p.name(), Namespace: namespace, Labels: labels}
	service := meta
	service.Labels = map[string]string{plantLabel: string(p.check), "takecare.agaetis.fr/mcp-server": "true"}
	out := []planted{{plantServices, &corev1.Service{APIVersion: "v1", Kind: "Service", ObjectMeta: service,
		Spec: corev1.ServiceSpec{Selector: labels, Ports: []corev1.ServicePort{{Name: "http", Port: plantPort, TargetPort: intstr.FromInt32(plantPort)}}}}}}
	if p.guarded {
		out = append(out, planted{plantPolicies, &networkingv1.NetworkPolicy{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy", ObjectMeta: meta,
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchLabels: labels},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
				Ingress: []networkingv1.NetworkPolicyIngressRule{{From: []networkingv1.NetworkPolicyPeer{
					fromTakeCare(map[string]string{"gateway.networking.k8s.io/gateway-name": demoGateway}),
					fromTakeCare(map[string]string{"app.kubernetes.io/name": "takecare", "app.kubernetes.io/component": "operator"}),
				}}},
			}}})
	}
	if p.image != "" {
		out = append(out, planted{plantPods, &corev1.Pod{APIVersion: "v1", Kind: "Pod", ObjectMeta: meta,
			Spec: corev1.PodSpec{
				// No node carries it: the Pod is never scheduled.
				NodeSelector:                 map[string]string{plantLabel: "never-scheduled"},
				AutomountServiceAccountToken: new(false),
				Containers: []corev1.Container{{Name: "server", Image: p.image,
					SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: new(false), RunAsNonRoot: new(true),
						Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}}}},
			}}})
	}
	return out
}

// demoGateway names the demo profile's Gateway (the chart's gateway.name).
const demoGateway = "agentgateway-proxy"

// fromTakeCare admits the pods of the demo's namespace carrying labels.
func fromTakeCare(labels map[string]string) networkingv1.NetworkPolicyPeer {
	return networkingv1.NetworkPolicyPeer{
		NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{corev1.LabelMetadataName: Namespace}},
		PodSelector:       &metav1.LabelSelector{MatchLabels: labels},
	}
}

// Planter creates one check's flaw, and nothing else.
type Planter interface {
	// Plant creates its objects and returns when the last one was created,
	// by the API server's clock.
	Plant(ctx context.Context) (time.Time, error)
}

// Healer deletes the planted objects, by their label, and nothing else.
type Healer interface {
	Heal(ctx context.Context) error
}

// Plants reads the planted objects, and nothing else.
type Plants interface {
	// Planted is what is planted, nil when nothing is.
	Planted(ctx context.Context) (*Planted, error)
}

// Planted is a flaw present in the app namespace.
type Planted struct {
	// Check is the check it was planted for, or several.
	Check string
	// Since is when its first object was created.
	Since     time.Time
	Namespace string
	// services are the names of its Services, which the findings name.
	services []string
}

type (
	kubePlanter struct {
		rc        rest.Interface
		namespace string
		plant     plant
	}
	kubeHealer struct {
		rc        rest.Interface
		namespace string
	}
	kubePlants struct {
		rc        rest.Interface
		namespace string
	}
)

// NewPlanter opens the training cluster the guard proved, to create the
// objects of one check's flaw in its app namespace: its transport refuses
// any other request.
func NewPlanter(cluster *Cluster, check string) (Planter, error) {
	p, err := plantOf(check)
	if err != nil {
		return nil, err
	}
	ns, err := cluster.plantNamespace()
	if err != nil {
		return nil, err
	}
	rc, err := cluster.restClient(planterOnly(ns, p))
	if err != nil {
		return nil, err
	}
	return &kubePlanter{rc: rc, namespace: ns, plant: p}, nil
}

// NewHealer opens it to delete the planted objects of that namespace, by
// their label.
func NewHealer(cluster *Cluster) (Healer, error) {
	ns, err := cluster.plantNamespace()
	if err != nil {
		return nil, err
	}
	rc, err := cluster.restClient(healerOnly(ns))
	if err != nil {
		return nil, err
	}
	return &kubeHealer{rc: rc, namespace: ns}, nil
}

// NewPlants opens it to list them.
func NewPlants(cluster *Cluster) (Plants, error) {
	ns, err := cluster.plantNamespace()
	if err != nil {
		return nil, err
	}
	rc, err := cluster.restClient(plantsOnly(ns))
	if err != nil {
		return nil, err
	}
	return &kubePlants{rc: rc, namespace: ns}, nil
}

// plantNamespace is the demo's app namespace, the only one a flaw is
// planted in. The name comes from the cluster: one that is no namespace of
// an application is refused, the demo's own platform namespace included.
func (c *Cluster) plantNamespace() (string, error) {
	if c == nil {
		return "", errNotProven
	}
	ns := c.appNamespace
	if len(validation.IsDNS1123Label(ns)) > 0 || slices.Contains([]string{Namespace, "kagent", "default", c.platformNamespace}, ns) || strings.HasPrefix(ns, "kube-") {
		return "", fmt.Errorf("%w: it is %q", errNoPlantNamespace, ns)
	}
	return ns, nil
}

// errNoPlantNamespace: nothing is ever planted in the demo's app namespace.
var errNoPlantNamespace = errors.New("a flaw is planted in an application's namespace only, and the demo's app namespace is none")

// restClient is a client for whole requests, JSON in and out, its
// transport fenced by only.
func (c *Cluster) restClient(only func(host string) func(http.RoundTripper) http.RoundTripper) (rest.Interface, error) {
	cfg, host, err := c.config()
	if err != nil {
		return nil, err
	}
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		return nil, err
	}
	cfg.ContentType = runtime.ContentTypeJSON
	cfg.AcceptContentTypes = runtime.ContentTypeJSON
	cfg.NegotiatedSerializer = serializer.NewCodecFactory(scheme).WithoutConversion()
	cfg.Wrap(only(host))
	rc, err := rest.UnversionedRESTClientFor(cfg)
	if err != nil {
		return nil, fmt.Errorf("open the training cluster: %w", err)
	}
	return rc, nil
}

func (k *kubePlanter) Plant(ctx context.Context) (time.Time, error) {
	var last time.Time
	for _, o := range k.plant.objects(k.namespace) {
		body, err := json.Marshal(o.obj)
		if err != nil {
			return last, err
		}
		raw, err := k.rc.Post().AbsPath(plantPath(k.namespace, o.kind)).SetHeader(contentType, runtime.ContentTypeJSON).Body(body).Do(ctx).Raw()
		if err != nil {
			return last, fmt.Errorf("plant one of the %s: %w", o.kind, err)
		}
		var got metav1.PartialObjectMetadata
		if err := json.Unmarshal(raw, &got); err != nil || got.CreationTimestamp.IsZero() {
			return last, fmt.Errorf("plant one of the %s: the API server returned no object", o.kind)
		}
		last = got.CreationTimestamp.Time
	}
	return last, nil
}

func (k *kubeHealer) Heal(ctx context.Context) error {
	for _, kind := range plantKinds {
		if err := k.rc.Delete().AbsPath(plantPath(k.namespace, kind)).Param(labelSelector, plantSelector).Do(ctx).Error(); err != nil {
			return fmt.Errorf("delete the planted %s: %w", kind, err)
		}
	}
	return nil
}

func (k *kubePlants) Planted(ctx context.Context) (*Planted, error) {
	out := &Planted{Namespace: k.namespace}
	var checks []string
	for _, kind := range plantKinds {
		raw, err := k.rc.Get().AbsPath(plantPath(k.namespace, kind)).Param(labelSelector, plantSelector).Do(ctx).Raw()
		if err != nil {
			return nil, fmt.Errorf("list the planted %s: %w", kind, err)
		}
		var l metav1.PartialObjectMetadataList
		if err := json.Unmarshal(raw, &l); err != nil {
			return nil, fmt.Errorf("list the planted %s: %w", kind, err)
		}
		for _, o := range l.Items {
			if c := o.Labels[plantLabel]; !slices.Contains(checks, c) {
				checks = append(checks, c)
			}
			if out.Since.IsZero() || o.CreationTimestamp.Time.Before(out.Since) {
				out.Since = o.CreationTimestamp.Time
			}
			if kind == plantServices {
				out.services = append(out.services, o.Name)
			}
		}
	}
	if len(checks) == 0 {
		return nil, nil
	}
	out.Check = strings.Join(checks, ", ")
	return out, nil
}

const labelSelector = "labelSelector"

// plantSelector selects what --plant makes: the plant's label, with the
// check of one of plants. An object that carries the label with another
// value is not the command's: it is neither listed nor deleted.
var plantSelector = plantLabel + " in (" + strings.Join(Plantable(), ",") + ")"

// plantQuery is the one query of the reads and the deletions.
var plantQuery = url.Values{labelSelector: {plantSelector}}.Encode()

// queryIs says whether req's query is want, with or without the timeout
// client-go adds to every request of a client that has one.
func queryIs(req *http.Request, want string) bool {
	q, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil {
		return false
	}
	if slices.Equal(q["timeout"], []string{requestTimeout.String()}) {
		q.Del("timeout")
	}
	return q.Encode() == want
}

// plantPath is the path of one of plantKinds in namespace.
func plantPath(namespace, kind string) string {
	if kind == plantPolicies {
		return "/apis/networking.k8s.io/v1/namespaces/" + namespace + "/" + kind
	}
	return "/api/v1/namespaces/" + namespace + "/" + kind
}

// inPlant says whether a path is one of kinds in namespace.
func inPlant(path, namespace string, kinds []string) bool {
	return slices.ContainsFunc(kinds, func(k string) bool { return path == plantPath(namespace, k) })
}

// planterOnly refuses, before it leaves the process, any request but a
// creation in the collections of p's objects, in namespace.
func planterOnly(namespace string, p plant) func(host string) func(http.RoundTripper) http.RoundTripper {
	objs := p.objects(namespace)
	kinds := make([]string, 0, len(objs))
	for _, o := range objs {
		kinds = append(kinds, o.kind)
	}
	return func(host string) func(http.RoundTripper) http.RoundTripper {
		return fence(host, "takecare training only plants the flaw of "+string(p.check)+" here, in its own cluster's "+namespace+" namespace", func(req *http.Request) bool {
			return req.Method == http.MethodPost && queryIs(req, "") && inPlant(req.URL.Path, namespace, kinds) &&
				req.Header.Get(contentType) == runtime.ContentTypeJSON
		})
	}
}

// healerOnly refuses any request but the deletion, by plantSelector, in
// plantKinds of namespace.
func healerOnly(namespace string) func(host string) func(http.RoundTripper) http.RoundTripper {
	return byPlantLabel(http.MethodDelete, namespace, "only deletes what it planted")
}

// plantsOnly refuses any request but the same lists.
func plantsOnly(namespace string) func(host string) func(http.RoundTripper) http.RoundTripper {
	return byPlantLabel(http.MethodGet, namespace, "only lists what it planted")
}

func byPlantLabel(method, namespace, what string) func(host string) func(http.RoundTripper) http.RoundTripper {
	return func(host string) func(http.RoundTripper) http.RoundTripper {
		return fence(host, "takecare training "+what+" here, by its label, in its own cluster's "+namespace+" namespace", func(req *http.Request) bool {
			return req.Method == method && queryIs(req, plantQuery) && inPlant(req.URL.Path, namespace, plantKinds)
		})
	}
}
