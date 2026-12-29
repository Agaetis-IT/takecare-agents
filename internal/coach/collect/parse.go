// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"regexp"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	utiljson "k8s.io/apimachinery/pkg/util/json"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// The kinds the collector reads, as apiVersion and kind (mcp.CoachKinds).
var (
	kindDeployment  = [2]string{"apps/v1", "Deployment"}
	kindStatefulSet = [2]string{"apps/v1", "StatefulSet"}
	kindHPA         = [2]string{"autoscaling/v2", "HorizontalPodAutoscaler"}
	kindQuota       = [2]string{"v1", "ResourceQuota"}
	kindLimitRange  = [2]string{"v1", "LimitRange"}
	kindPDB         = [2]string{"policy/v1", "PodDisruptionBudget"}
	kindVPA         = [2]string{groupVPA + "/v1", "VerticalPodAutoscaler"}
)

// errShape is every answer the collector does not know: it never holds
// what the answer said. errPart is a list that says it is not whole.
var (
	errShape = errors.New("unrecognized answer")
	errPart  = errors.New("the list goes on")
)

// maxItems bounds each list kept of an object, since the checks go through
// them together and a review keeps them to its end: containers, a pod's
// labels, metrics, policies, recommendations, limit items, a selector's
// requirements and their values. Kubernetes sets no
// bound; a hundred is several times what a pod that runs holds (the floor
// itself lists 16 containers). An object past it is not read.
const maxItems = 100

func tooMany(lengths ...int) bool { return slices.Max(lengths) > maxItems }

// resources are the two the checks read, in the facts' order.
var resources = []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory}

// quantity is an amount as an object writes it. Its text is checked before
// it is parsed: the work of parsing and comparing one grows with its
// exponent, which the API's own pattern does not bound.
type quantity struct{ resource.Quantity }

// maxQuantity is the longest text of a quantity: an int64 has 19 digits.
const maxQuantity = 32

var quantityText = regexp.MustCompile(`^"?\+?([0-9]+\.?[0-9]*|\.[0-9]+)([KMGTPE]i|[numkMGTPE]|[eE][+-]?[0-9]{1,2})?"?$`)

func (q *quantity) UnmarshalJSON(raw []byte) error {
	if len(bytes.Trim(raw, `"`)) > maxQuantity || !quantityText.Match(raw) {
		return errShape
	}
	return q.Quantity.UnmarshalJSON(raw)
}

// amounts are the quantities kept of a requests, limits or bounds map.
type amounts struct {
	CPU    *quantity `json:"cpu"`
	Memory *quantity `json:"memory"`
}

func (a amounts) of(r corev1.ResourceName) *quantity {
	if r == corev1.ResourceCPU {
		return a.CPU
	}
	return a.Memory
}

type requirements struct {
	Requests amounts `json:"requests"`
	Limits   amounts `json:"limits"`
}

// request is the one for r of the pod created from the template: its own,
// or its limit, which Kubernetes copies. Nil without either.
func (q requirements) request(r corev1.ResourceName) *quantity {
	if own := q.Requests.of(r); own != nil {
		return own
	}
	return q.Limits.of(r)
}

// container is a container of a pod template that runs with the pod: a
// container, or a sidecar (an init container that always restarts).
type container struct {
	name, path string
	resources  requirements
	sidecar    bool
}

// starter is an init container that ends before the pod's containers start,
// beside the sidecars before it: a pod reserves the larger of the two.
type starter struct {
	resources requirements
	sidecars  int
}

// workload is what is kept of a Deployment or a StatefulSet.
type workload struct {
	ref v1alpha1.WorkloadRef
	// replicas are those asked for, and running the pods there are, which a
	// quota already counts: none when the status does not say.
	// ready are those of them that surely are on a node, and host says that
	// they are on its network.
	replicas, running, ready int
	host                     bool
	labels                   labels.Set
	containers               []container
	starters                 []starter
	// pod is the pod-level resources, which replace the containers' sums.
	pod requirements
	// overhead is what the pod takes beside its containers. unweighed says
	// that a RuntimeClass, which is not read, may give it one.
	overhead  amounts
	unweighed bool
	// hpas scale it, and vpas act on it: one in Off only recommends. Set
	// by link, by name.
	hpas []*autoscaler
	vpas []*vpa
	// unsure says that an autoscaler names it at a version the Coach does
	// not read: how it scales is not known. Set by link.
	unsure bool
	// budgets are the indices of those that select its pods. Set by
	// disruption.
	budgets []int
}

// metric is one metric of an autoscaler; resource is empty for a custom or
// external one, container for a pod's sum.
type metric struct {
	resource              corev1.ResourceName
	container, targetType string
	// utilization is the target of that type, in percent.
	utilization int32
}

// autoscaler is what is kept of a HorizontalPodAutoscaler. target is nil
// when it scales another kind than the Coach's; named is then the workload
// it names at another version than apps/v1.
type autoscaler struct {
	name         string
	target       *v1alpha1.WorkloadRef
	named        *v1alpha1.WorkloadRef
	least, most  int
	metrics      []metric
	able, active metav1.ConditionStatus
}

// quota is what is kept of a ResourceQuota: scoped says that it counts some
// pods only.
type quota struct {
	name       string
	hard, used map[string]*quantity
	scoped     bool
}

// limitRange is what is kept of a LimitRange.
type limitRange struct {
	name  string
	items []limitItem
}

type limitItem struct {
	Type           corev1.LimitType `json:"type"`
	Min            amounts          `json:"min"`
	Max            amounts          `json:"max"`
	Default        amounts          `json:"default"`
	DefaultRequest amounts          `json:"defaultRequest"`
}

// budget is what is kept of a PodDisruptionBudget: field is the one it
// sets, minAvailable or maxUnavailable.
type budget struct {
	name     string
	selector labels.Selector
	field    string
	value    intstr.IntOrString
}

// vpa is what is kept of a VerticalPodAutoscaler: targets are its
// recommendation, by container; target is nil when it acts on another kind
// than the Coach's.
type vpa struct {
	name     string
	target   *v1alpha1.WorkloadRef
	mode     string
	policies []vpaPolicy
	targets  map[string]amounts
}

type vpaPolicy struct {
	ContainerName       string                `json:"containerName"`
	Mode                string                `json:"mode"`
	MinAllowed          amounts               `json:"minAllowed"`
	MaxAllowed          amounts               `json:"maxAllowed"`
	ControlledResources []corev1.ResourceName `json:"controlledResources"`
	ControlledValues    string                `json:"controlledValues"`
}

// decode reads JSON into a type that names the kept fields only, so that
// everything else, environment values included, is dropped here.
func decode[T any](raw json.RawMessage) (T, error) {
	var out T
	if err := utiljson.Unmarshal(raw, &out); err != nil {
		return out, errShape
	}
	return out, nil
}

// parseList reads the names a resources_list answer holds. The pinned
// server says there is no object with an empty text and nothing else; any
// other answer without a name is not understood, never "there is none".
func parseList(res mcp.Result, kind [2]string, namespace string) ([]string, error) {
	if len(res.Structured) == 0 {
		if res.Text == "" && res.Texts == 1 {
			return nil, nil
		}
		return nil, errShape
	}
	table, err := decode[struct {
		Continue string `json:"continue"`
		Metadata struct {
			Continue string `json:"continue"`
		} `json:"metadata"`
		Items []struct {
			APIVersion string `json:"apiVersion"`
			Kind       string `json:"kind"`
			Name       string `json:"Name"`
			Namespace  string `json:"Namespace"`
		} `json:"items"`
	}](res.Structured)
	switch {
	case err != nil:
		return nil, errShape
	case table.Continue != "" || table.Metadata.Continue != "" || len(table.Items) > maxGets:
		return nil, errPart
	case len(table.Items) == 0:
		return nil, errShape
	}
	names := make([]string, 0, len(table.Items))
	for _, it := range table.Items {
		if [2]string{it.APIVersion, it.Kind} != kind || it.Namespace != namespace || len(validation.IsDNS1123Subdomain(it.Name)) > 0 {
			return nil, errShape
		}
		names = append(names, it.Name)
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// parseObject reads a resources_get answer and checks it is the object
// asked for.
func parseObject(raw json.RawMessage, kind [2]string, namespace, name string) (any, error) {
	o, err := decode[struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
		Metadata   struct {
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
		} `json:"metadata"`
	}](raw)
	if err != nil || [2]string{o.APIVersion, o.Kind} != kind || o.Metadata.Namespace != namespace || o.Metadata.Name != name {
		return nil, errShape
	}
	switch kind {
	case kindDeployment, kindStatefulSet:
		return parseWorkload(raw, v1alpha1.WorkloadRef{Namespace: v1alpha1.Namespace(namespace), Kind: v1alpha1.PeakWorkloadKind(kind[1]), Name: name})
	case kindHPA:
		return parseHPA(raw, namespace, name)
	case kindQuota:
		return parseQuota(raw, name)
	case kindLimitRange:
		return parseLimitRange(raw, name)
	case kindPDB:
		return parsePDB(raw, name)
	case kindVPA:
		return parseVPA(raw, namespace, name)
	case mcp.CoachNodePool:
		return parseNodePool(raw, name)
	}
	return nil, errShape
}

func parseWorkload(raw json.RawMessage, ref v1alpha1.WorkloadRef) (*workload, error) {
	type rawContainer struct {
		Name          string       `json:"name"`
		RestartPolicy string       `json:"restartPolicy"`
		Resources     requirements `json:"resources"`
	}
	o, err := decode[struct {
		Spec struct {
			Replicas *int32 `json:"replicas"`
			Template struct {
				Metadata struct {
					Labels labels.Set `json:"labels"`
				} `json:"metadata"`
				Spec struct {
					Resources        requirements   `json:"resources"`
					InitContainers   []rawContainer `json:"initContainers"`
					Containers       []rawContainer `json:"containers"`
					RuntimeClassName string         `json:"runtimeClassName"`
					Overhead         *amounts       `json:"overhead"`
					HostNetwork      bool           `json:"hostNetwork"`
				} `json:"spec"`
			} `json:"template"`
		} `json:"spec"`
		Status struct {
			Replicas      int32 `json:"replicas"`
			ReadyReplicas int32 `json:"readyReplicas"`
		} `json:"status"`
	}](raw)
	pod := o.Spec.Template.Spec
	if err != nil || o.Status.Replicas < 0 || o.Status.ReadyReplicas < 0 || len(pod.Containers) == 0 || tooMany(len(pod.Containers), len(pod.InitContainers), len(o.Spec.Template.Metadata.Labels)) {
		return nil, errShape
	}
	w := &workload{ref: ref, replicas: 1, running: int(o.Status.Replicas), labels: o.Spec.Template.Metadata.Labels, pod: pod.Resources,
		ready: int(o.Status.ReadyReplicas), host: pod.HostNetwork, unweighed: pod.RuntimeClassName != "" && pod.Overhead == nil}
	if pod.Overhead != nil {
		w.overhead = *pod.Overhead
	}
	if n := o.Spec.Replicas; n != nil {
		if *n < 0 {
			return nil, errShape
		}
		w.replicas = int(*n)
	}
	add := func(path string, c rawContainer, sidecar bool) bool {
		w.containers = append(w.containers, container{name: c.Name, path: path + "[" + c.Name + "]", resources: c.Resources, sidecar: sidecar})
		return len(validation.IsDNS1123Label(c.Name)) == 0
	}
	for _, c := range pod.Containers {
		if !add("spec.template.spec.containers", c, false) {
			return nil, errShape
		}
	}
	for _, c := range pod.InitContainers {
		if c.RestartPolicy != string(corev1.ContainerRestartPolicyAlways) {
			w.starters = append(w.starters, starter{resources: c.Resources, sidecars: len(w.containers) - len(pod.Containers)})
		} else if !add("spec.template.spec.initContainers", c, true) {
			return nil, errShape
		}
	}
	return w, nil
}

// Metric and target types of autoscaling/v2.
const (
	metricResource          = "Resource"
	metricContainerResource = "ContainerResource"
	targetUtilization       = "Utilization"
	// requestsOnly leaves a container's limit where it is.
	requestsOnly = "RequestsOnly"
)

type rawMetric struct {
	Name      corev1.ResourceName `json:"name"`
	Container string              `json:"container"`
	Target    struct {
		Type               string `json:"type"`
		AverageUtilization int32  `json:"averageUtilization"`
	} `json:"target"`
}

func parseHPA(raw json.RawMessage, namespace, name string) (*autoscaler, error) {
	o, err := decode[struct {
		Spec struct {
			ScaleTargetRef targetRef `json:"scaleTargetRef"`
			MinReplicas    *int32    `json:"minReplicas"`
			MaxReplicas    int32     `json:"maxReplicas"`
			Metrics        []struct {
				Type              string     `json:"type"`
				Resource          *rawMetric `json:"resource"`
				ContainerResource *rawMetric `json:"containerResource"`
				Pods              *rawMetric `json:"pods"`
				Object            *rawMetric `json:"object"`
				External          *rawMetric `json:"external"`
			} `json:"metrics"`
		} `json:"spec"`
		Status struct {
			Conditions []struct {
				Type   string                 `json:"type"`
				Status metav1.ConditionStatus `json:"status"`
			} `json:"conditions"`
		} `json:"status"`
	}](raw)
	to := o.Spec.ScaleTargetRef
	if err != nil || to.Kind == "" || to.Name == "" || o.Spec.MaxReplicas < 1 || tooMany(len(o.Spec.Metrics)) {
		return nil, errShape
	}
	h := &autoscaler{name: name, least: 1, most: int(o.Spec.MaxReplicas)}
	if n := o.Spec.MinReplicas; n != nil {
		if *n < 0 {
			return nil, errShape
		}
		h.least = int(*n)
	}
	// The HPA controller matches on the group only (horizontal.go,
	// RESTMappings): a workload named at another version of apps, even an
	// empty one, is scaled too, and is a blind spot here. Any other group is
	// another kind's, and so is what does not parse, which scales nothing,
	// and a name no workload can have.
	if gv, err := schema.ParseGroupVersion(to.APIVersion); err == nil && gv.Group == "apps" && to.valid() {
		h.named = to.workload(namespace)
	}
	if to.APIVersion == kindDeployment[0] {
		h.target, h.named = h.named, nil
	}
	for _, m := range o.Spec.Metrics {
		src := map[string]*rawMetric{metricResource: m.Resource, metricContainerResource: m.ContainerResource,
			"Pods": m.Pods, "Object": m.Object, "External": m.External}[m.Type]
		if src == nil || !slices.Contains([]string{targetUtilization, "Value", "AverageValue"}, src.Target.Type) ||
			src.Target.Type == targetUtilization && src.Target.AverageUtilization < 1 {
			return nil, errShape
		}
		kept := metric{targetType: src.Target.Type, utilization: src.Target.AverageUtilization}
		if m.Type == metricResource || m.Type == metricContainerResource {
			if m.Type == metricContainerResource {
				kept.container = src.Container
			}
			if kept.resource = src.Name; src.Name == "" || (m.Type == metricContainerResource) != (kept.container != "") {
				return nil, errShape
			}
		}
		h.metrics = append(h.metrics, kept)
	}
	if len(h.metrics) == 0 {
		// The API's default: 80 % of the CPU requests.
		h.metrics = []metric{{resource: corev1.ResourceCPU, targetType: targetUtilization, utilization: 80}}
	}
	for _, c := range o.Status.Conditions {
		if !slices.Contains([]metav1.ConditionStatus{metav1.ConditionTrue, metav1.ConditionFalse, metav1.ConditionUnknown}, c.Status) {
			return nil, errShape
		}
		switch c.Type {
		case conditionAble:
			h.able = c.Status
		case conditionActive:
			h.active = c.Status
		}
	}
	return h, nil
}

// targetRef names what an autoscaler scales.
type targetRef struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
}

func (t targetRef) valid() bool {
	return t.Kind != "" && len(validation.IsDNS1123Subdomain(t.Name)) == 0
}

// workload is the Deployment or StatefulSet it names, by its kind alone, as
// the VPA finds its own, whatever the apiVersion says (VPA 1.8.1,
// pkg/target/fetcher.go); nil for another kind.
func (t targetRef) workload(namespace string) *v1alpha1.WorkloadRef {
	if t.Kind != kindDeployment[1] && t.Kind != kindStatefulSet[1] {
		return nil
	}
	return &v1alpha1.WorkloadRef{Namespace: v1alpha1.Namespace(namespace), Kind: v1alpha1.PeakWorkloadKind(t.Kind), Name: t.Name}
}

// parseQuota keeps the amounts of a quota. One whose status holds none, or
// an amount without its use, says nothing yet: it is not read.
func parseQuota(raw json.RawMessage, name string) (*quota, error) {
	o, err := decode[struct {
		Spec struct {
			Scopes        []string        `json:"scopes"`
			ScopeSelector json.RawMessage `json:"scopeSelector"`
		} `json:"spec"`
		Status struct {
			Hard map[string]*quantity `json:"hard"`
			Used map[string]*quantity `json:"used"`
		} `json:"status"`
	}](raw)
	if err != nil || len(o.Status.Hard) == 0 || tooMany(len(o.Status.Hard), len(o.Status.Used)) {
		return nil, errShape
	}
	for name, hard := range o.Status.Hard {
		if hard == nil || o.Status.Used[name] == nil {
			return nil, errShape
		}
	}
	return &quota{name: name, hard: o.Status.Hard, used: o.Status.Used, scoped: len(o.Spec.Scopes) > 0 || len(o.Spec.ScopeSelector) > 0}, nil
}

func parseLimitRange(raw json.RawMessage, name string) (*limitRange, error) {
	o, err := decode[struct {
		Spec struct {
			Limits []limitItem `json:"limits"`
		} `json:"spec"`
	}](raw)
	if err != nil || o.Spec.Limits == nil || tooMany(len(o.Spec.Limits)) {
		return nil, errShape
	}
	for _, l := range o.Spec.Limits {
		if !slices.Contains([]corev1.LimitType{corev1.LimitTypeContainer, corev1.LimitTypePod, corev1.LimitTypePersistentVolumeClaim}, l.Type) {
			return nil, errShape
		}
	}
	return &limitRange{name: name, items: o.Spec.Limits}, nil
}

// The two fields a budget may set.
const (
	fieldMinAvailable   = "minAvailable"
	fieldMaxUnavailable = "maxUnavailable"
)

// percentage is a budget's value that is not a count of pods.
var percentage = regexp.MustCompile(`^(100|[0-9]{1,2})%$`)

func parsePDB(raw json.RawMessage, name string) (*budget, error) {
	o, err := decode[struct {
		Spec struct {
			MinAvailable   *intstr.IntOrString   `json:"minAvailable"`
			MaxUnavailable *intstr.IntOrString   `json:"maxUnavailable"`
			Selector       *metav1.LabelSelector `json:"selector"`
		} `json:"spec"`
	}](raw)
	if err != nil || (o.Spec.MinAvailable == nil) == (o.Spec.MaxUnavailable == nil) {
		return nil, errShape
	}
	b := &budget{name: name, field: fieldMinAvailable}
	v := o.Spec.MinAvailable
	if v == nil {
		b.field, v = fieldMaxUnavailable, o.Spec.MaxUnavailable
	}
	b.value = *v
	if v.Type == intstr.String && !percentage.MatchString(v.StrVal) || v.IntVal < 0 {
		return nil, errShape
	}
	if s := o.Spec.Selector; s != nil {
		// A label is a key and its one value.
		values := len(s.MatchLabels)
		for _, e := range s.MatchExpressions {
			values += len(e.Values)
		}
		if tooMany(len(s.MatchExpressions), values) {
			return nil, errShape
		}
	}
	// policy/v1: no selector selects no pod, an empty one every pod.
	if b.selector, err = metav1.LabelSelectorAsSelector(o.Spec.Selector); err != nil {
		return nil, errShape
	}
	return b, nil
}

const (
	// anyContainer names the policy of the containers that have none.
	anyContainer = "*"
	// vpaOff and vpaAuto are update modes, and a container policy's two.
	vpaOff      = "Off"
	vpaAuto     = "Auto"
	vpaInitial  = "Initial"
	vpaRecreate = "Recreate"
	vpaInPlace  = "InPlaceOrRecreate"
)

func parseVPA(raw json.RawMessage, namespace, name string) (*vpa, error) {
	o, err := decode[struct {
		Spec struct {
			TargetRef    targetRef `json:"targetRef"`
			UpdatePolicy struct {
				UpdateMode string `json:"updateMode"`
			} `json:"updatePolicy"`
			ResourcePolicy struct {
				ContainerPolicies []vpaPolicy `json:"containerPolicies"`
			} `json:"resourcePolicy"`
		} `json:"spec"`
		Status struct {
			Recommendation struct {
				ContainerRecommendations []struct {
					ContainerName string  `json:"containerName"`
					Target        amounts `json:"target"`
				} `json:"containerRecommendations"`
			} `json:"recommendation"`
		} `json:"status"`
	}](raw)
	mode := cmp.Or(o.Spec.UpdatePolicy.UpdateMode, vpaRecreate)
	if err != nil || !o.Spec.TargetRef.valid() || !slices.Contains([]string{vpaOff, vpaInitial, vpaRecreate, vpaAuto, vpaInPlace, "InPlace"}, mode) ||
		tooMany(len(o.Spec.ResourcePolicy.ContainerPolicies), len(o.Status.Recommendation.ContainerRecommendations)) {
		return nil, errShape
	}
	for _, p := range o.Spec.ResourcePolicy.ContainerPolicies {
		if len(p.ControlledResources) > len(resources) || p.ContainerName != anyContainer && len(validation.IsDNS1123Label(p.ContainerName)) > 0 ||
			!slices.Contains([]string{"", vpaAuto, vpaOff}, p.Mode) ||
			!slices.Contains([]string{"", "RequestsAndLimits", requestsOnly}, p.ControlledValues) ||
			slices.ContainsFunc(p.ControlledResources, func(r corev1.ResourceName) bool { return !slices.Contains(resources, r) }) {
			return nil, errShape
		}
	}
	v := &vpa{name: name, target: o.Spec.TargetRef.workload(namespace), mode: mode, policies: o.Spec.ResourcePolicy.ContainerPolicies, targets: map[string]amounts{}}
	for _, c := range o.Status.Recommendation.ContainerRecommendations {
		v.targets[c.ContainerName] = c.Target
	}
	return v, nil
}
