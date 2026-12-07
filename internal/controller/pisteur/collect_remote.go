// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/controller/connector"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/pisteur"
)

// Caller calls a tool on a connector's server: *mcp.Client.
type Caller interface {
	Call(ctx context.Context, ep mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error)
}

// Bounds of what one sweep reads through its connectors.
const (
	// remoteTimeout bounds the reads through the connectors: past it the
	// sweep fails at collect and says so, never a pass for what it could
	// not read.
	remoteTimeout = 2 * time.Minute
	// maxGets bounds the objects one sweep gets one by one.
	maxGets = 2000
	// maxMapEntries bounds the Map entries one sweep reads.
	maxMapEntries  = 1000
	getConcurrency = 8
	toolList       = "resources_list"
	toolGet        = "resources_get"
)

// The API versions read through a connector.
const (
	apiRBAC   = "rbac.authorization.k8s.io/v1"
	apiKagent = kagentGroup + "/" + kagentVersion
)

// The API versions and kinds read through a connector (mcp.PisteurKinds).
var (
	objPod                = [2]string{"v1", "Pod"}
	objService            = [2]string{"v1", "Service"}
	objNetworkPolicy      = [2]string{"networking.k8s.io/v1", "NetworkPolicy"}
	objRole               = [2]string{apiRBAC, "Role"}
	objRoleBinding        = [2]string{apiRBAC, "RoleBinding"}
	objClusterRole        = [2]string{apiRBAC, "ClusterRole"}
	objClusterRoleBinding = [2]string{apiRBAC, "ClusterRoleBinding"}
	objAgent              = [2]string{apiKagent, "Agent"}
	objSandboxAgent       = [2]string{apiKagent, "SandboxAgent"}
	objModelConfig        = [2]string{apiKagent, "ModelConfig"}
	objRemoteMCPServer    = [2]string{apiKagent, "RemoteMCPServer"}
)

// agentChecks are the checks of an agent: a kagent kind the connector may
// not list is their blind spot there (spec 17 §5).
var agentChecks = []v1alpha1.PisteurCheck{
	v1alpha1.CheckAGT01, v1alpha1.CheckAGT02, v1alpha1.CheckAGT03, v1alpha1.CheckAGT04,
	v1alpha1.CheckGW01, v1alpha1.CheckSUP01, v1alpha1.CheckTRC01,
}

// kagentChecks are the checks each kagent kind feeds.
var kagentChecks = map[[2]string][]v1alpha1.PisteurCheck{
	objAgent:           agentChecks,
	objSandboxAgent:    agentChecks,
	objModelConfig:     {v1alpha1.CheckAGT03},
	objRemoteMCPServer: {v1alpha1.CheckMCP01, v1alpha1.CheckMCP02, v1alpha1.CheckMCP03},
}

// failure is how a read through a connector failed.
type failure int

const (
	readOK failure = iota
	// forbidden: the connector's identity may not read the kind.
	forbidden
	// notServed: the cluster does not serve the kind; nothing to read.
	notServed
	// notFound: the object went between its list and its get.
	notFound
	// unreachable: the call failed, or its answer is not one the
	// collector knows.
	unreachable
)

var (
	errTooMany      = errors.New("too many objects to read through the connectors")
	errUnrecognized = errors.New("unrecognized answer")
)

// reader reads through one cluster connector.
type reader struct {
	caller Caller
	name   string
	ep     mcp.Endpoint
	// gets counts the gets of the sweep, all connectors together, and max
	// bounds them.
	gets *int
	max  int
	mu   *sync.Mutex
}

// listed is an object a resources_list answer names: its name and labels,
// the only columns read; Labels is nil when the answer has no such column.
type listed struct {
	Name   string
	Labels map[string]string
}

// call runs a tool and classes its failure; an error only when ctx ended.
func (rd *reader) call(ctx context.Context, tool string, args map[string]any) (mcp.Result, failure, error) {
	res, err := rd.caller.Call(ctx, rd.ep, tool, args)
	switch {
	case ctx.Err() != nil:
		return res, readOK, fmt.Errorf("%s on %s: %w", tool, rd.name, ctx.Err())
	case err != nil:
		return res, unreachable, nil
	case !res.IsError:
		return res, readOK, nil
	// The shapes kubernetes-mcp-server v0.0.67 gives (the Mécano's
	// collector reads them the same way); the server's text is never kept.
	case strings.Contains(res.Text, " is forbidden: "):
		return res, forbidden, nil
	case strings.Contains(res.Text, "no matches for kind"), strings.Contains(res.Text, "the server could not find the requested resource"):
		return res, notServed, nil
	case strings.Contains(res.Text, " not found"):
		return res, notFound, nil
	}
	return res, unreachable, nil
}

func args(kind [2]string, namespace, name string) map[string]any {
	a := map[string]any{"apiVersion": kind[0], "kind": kind[1]}
	if namespace != "" {
		a["namespace"] = namespace
	}
	if name != "" {
		a["name"] = name
	}
	return a
}

// list lists a kind ("" for a cluster-scoped one) and checks every item is
// of the kind and namespace asked.
func (rd *reader) list(ctx context.Context, kind [2]string, namespace string) ([]listed, failure, error) {
	res, f, err := rd.call(ctx, toolList, args(kind, namespace, ""))
	if err != nil || f != readOK {
		return nil, f, err
	}
	items, err := parseList(res, kind, namespace)
	if err != nil {
		return nil, unreachable, nil
	}
	return items, readOK, nil
}

func parseList(res mcp.Result, kind [2]string, namespace string) ([]listed, error) {
	if len(res.Structured) == 0 {
		if strings.TrimSpace(res.Text) == "" {
			return nil, nil // no object of the kind: the server answers empty
		}
		return nil, errUnrecognized
	}
	var content struct {
		Items *[]struct {
			APIVersion string  `json:"apiVersion"`
			Kind       string  `json:"kind"`
			Name       string  `json:"Name"`
			Namespace  string  `json:"Namespace"`
			Labels     *string `json:"Labels"`
		} `json:"items"`
	}
	if err := json.Unmarshal(res.Structured, &content); err != nil || content.Items == nil {
		return nil, errUnrecognized
	}
	out := make([]listed, 0, len(*content.Items))
	for _, it := range *content.Items {
		if it.APIVersion != kind[0] || it.Kind != kind[1] || it.Name == "" || it.Namespace != namespace {
			return nil, errUnrecognized
		}
		l := listed{Name: it.Name}
		if it.Labels != nil {
			l.Labels = map[string]string{}
			for pair := range strings.SplitSeq(*it.Labels, ",") {
				if k, v, ok := strings.Cut(pair, "="); ok {
					l.Labels[k] = v
				}
			}
		}
		out = append(out, l)
	}
	return out, nil
}

// get gets each named object of a kind, getConcurrency at a time, into
// decode, which keeps what it needs of each; an object gone since its list
// is skipped. The first failure ends the reads of the kind.
func (rd *reader) get(ctx context.Context, kind [2]string, namespace string, names []string, decode func(json.RawMessage) error) (failure, error) {
	rd.mu.Lock()
	*rd.gets += len(names)
	over := *rd.gets > rd.max
	rd.mu.Unlock()
	if over {
		return readOK, fmt.Errorf("%w: more than %d", errTooMany, rd.max)
	}
	answers := make([]json.RawMessage, len(names))
	fails := make([]failure, len(names))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(getConcurrency)
	for i, n := range names {
		g.Go(func() error {
			res, f, err := rd.call(gctx, toolGet, args(kind, namespace, n))
			if err != nil {
				return err
			}
			if f == readOK && !object(res.Structured, kind, namespace, n) {
				f = unreachable
			}
			answers[i], fails[i] = res.Structured, f
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return readOK, err
	}
	// In the list's order, whatever order the calls ended in.
	for i := range names {
		switch fails[i] {
		case readOK:
			if err := decode(answers[i]); err != nil {
				return unreachable, nil
			}
		case notFound:
		default:
			return fails[i], nil
		}
	}
	return readOK, nil
}

// object says whether a resources_get answer is the object asked.
func object(raw json.RawMessage, kind [2]string, namespace, name string) bool {
	var o struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
		Metadata   struct {
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		} `json:"metadata"`
	}
	return json.Unmarshal(raw, &o) == nil && o.APIVersion == kind[0] && o.Kind == kind[1] &&
		o.Metadata.Name == name && o.Metadata.Namespace == namespace
}

// listGet lists a kind, then gets each of its objects.
func (rd *reader) listGet(ctx context.Context, kind [2]string, namespace string, decode func(json.RawMessage) error) (failure, error) {
	items, f, err := rd.list(ctx, kind, namespace)
	if err != nil || f != readOK {
		return f, err
	}
	return rd.get(ctx, kind, namespace, names(items), decode)
}

func names(items []listed) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Name
	}
	return out
}

// into decodes an answer into a typed object appended to a list.
func into[T any](list *[]T) func(json.RawMessage) error {
	return func(raw json.RawMessage) error {
		var o T
		if err := json.Unmarshal(raw, &o); err != nil {
			return err
		}
		*list = append(*list, o)
		return nil
	}
}

func intoUnstructured(list *[]unstructured.Unstructured) func(json.RawMessage) error {
	return func(raw json.RawMessage) error {
		var o unstructured.Unstructured
		if err := o.UnmarshalJSON(raw); err != nil {
			return err
		}
		*list = append(*list, o)
		return nil
	}
}

// collectRemote reads, through the Pisteur's cluster connectors, the
// scope's namespaces beyond TakeCare's two and the cluster-wide RBAC
// objects, then the Map through its map connector (spec 17 §5.3, §8). A
// namespace no bound connector reads is in NotRead; what a connector could
// not read is a blind spot of the checks that need it, never a pass.
func (r *Reconciler) collectRemote(ctx context.Context, p *v1alpha1.TakeCarePisteur, inv *pisteur.Inventory) error {
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(r.remoteTimeout, remoteTimeout))
	defer cancel()
	var customer []string
	for _, ns := range p.Spec.Scope.Namespaces {
		if s := string(ns); s != r.OperatorNamespace && s != r.EngineNamespace && !slices.Contains(customer, s) {
			customer = append(customer, s)
		}
	}
	slices.Sort(customer)
	readers, err := r.readers(ctx, p, customer)
	if err != nil {
		return err
	}
	for _, ns := range customer {
		i := slices.IndexFunc(readers, func(rd *reader) bool { return rd != nil && slices.Contains(rd.ep.Namespaces, ns) })
		if i < 0 {
			inv.NotRead = append(inv.NotRead, ns)
			continue
		}
		if err := r.readNamespace(ctx, readers[i], ns, inv); err != nil {
			return err
		}
	}
	if err := clusterRBAC(ctx, readers, inv); err != nil {
		return err
	}
	return r.readEntities(ctx, p, inv)
}

// readers are the bound cluster connectors the collector reads through,
// sorted by name: a kubernetes connector of this cluster, each with the
// scope's namespaces it reads. One whose endpoint cannot be resolved is
// nil: it is unreachable.
func (r *Reconciler) readers(ctx context.Context, p *v1alpha1.TakeCarePisteur, customer []string) ([]*reader, error) {
	gets, mu := new(int), &sync.Mutex{}
	var out []*reader
	for _, name := range slices.Sorted(slices.Values(p.Spec.Connectors.Cluster)) {
		var c v1alpha1.TakeCareConnector
		switch err := r.Get(ctx, client.ObjectKey{Namespace: r.OperatorNamespace, Name: name}, &c); {
		case apierrors.IsNotFound(err):
			continue
		case err != nil:
			return nil, fmt.Errorf("get connector %s: %w", name, err)
		}
		// A workload cluster's connector reads another cluster (ADR
		// 0016): its namespaces are not this platform's.
		if !slices.Contains(c.Spec.Types, v1alpha1.ConnectorCluster) || c.Spec.Kubernetes == nil || connector.ClusterOf(&c) != "" {
			continue
		}
		var namespaces []string
		for _, ns := range c.Spec.Kubernetes.Namespaces {
			if slices.Contains(customer, string(ns)) {
				namespaces = append(namespaces, string(ns))
			}
		}
		ep, err := connector.PisteurEndpoint(ctx, r.Client, &c, namespaces)
		if err != nil {
			out = append(out, &reader{name: name, ep: mcp.Endpoint{Namespaces: namespaces}})
			continue
		}
		out = append(out, &reader{caller: r.Caller, name: name, ep: ep, gets: gets, max: cmp.Or(r.maxGets, maxGets), mu: mu})
	}
	return out, nil
}

// readNamespace reads one namespace of the customer's through a connector:
// its kagent kinds, Services, the pods of its agents and MCP servers, its
// NetworkPolicies, Roles and RoleBindings. A connector it cannot reach
// leaves the whole namespace a blind spot, with nothing of it kept.
func (r *Reconciler) readNamespace(ctx context.Context, rd *reader, ns string, inv *pisteur.Inventory) error {
	unreached := func() error {
		inv.AddBlind(v1alpha1.BlindSpotConnectorUnreachable, append(slices.Clone(pisteur.NamespaceChecks), pisteur.RightsChecks...)...)
		return nil
	}
	if rd.caller == nil {
		return unreached()
	}
	var (
		kagent       = map[[2]string][]unstructured.Unstructured{}
		services     []corev1.Service
		policies     []networkingv1.NetworkPolicy
		roles        []rbacv1.Role
		bindings     []rbacv1.RoleBinding
		kagentDenied []v1alpha1.PisteurCheck
	)
	for _, k := range [][2]string{objAgent, objSandboxAgent, objModelConfig, objRemoteMCPServer} {
		var objs []unstructured.Unstructured
		f, err := rd.listGet(ctx, k, ns, intoUnstructured(&objs))
		switch {
		case err != nil:
			return err
		case f == forbidden:
			kagentDenied = append(kagentDenied, kagentChecks[k]...)
		case f == unreachable:
			return unreached()
		}
		kagent[k] = objs
	}
	for _, step := range []struct {
		kind   [2]string
		decode func(json.RawMessage) error
	}{{objService, into(&services)}, {objNetworkPolicy, into(&policies)}} {
		switch f, err := rd.listGet(ctx, step.kind, ns, step.decode); {
		case err != nil:
			return err
		case f != readOK && f != notServed:
			return unreached()
		}
	}
	rbacDenied := false
	for _, step := range []struct {
		kind   [2]string
		decode func(json.RawMessage) error
	}{{objRole, into(&roles)}, {objRoleBinding, into(&bindings)}} {
		switch f, err := rd.listGet(ctx, step.kind, ns, step.decode); {
		case err != nil:
			return err
		case f == forbidden:
			rbacDenied = true
		case f != readOK:
			return unreached()
		}
	}
	pods, f, err := r.readPods(ctx, rd, ns, kagent, services)
	switch {
	case err != nil:
		return err
	case f != readOK:
		return unreached()
	}

	inv.AddBlind(v1alpha1.BlindSpotKagentKindNotListed, kagentDenied...)
	if rbacDenied {
		inv.AddBlind(v1alpha1.BlindSpotRBACOptInMissing, pisteur.RightsChecks...)
		roles, bindings = nil, nil
	}
	for i := range kagent[objModelConfig] {
		addModelConfig(inv, &kagent[objModelConfig][i])
	}
	for _, k := range [][2]string{objAgent, objSandboxAgent} {
		for i := range kagent[k] {
			inv.Agents = append(inv.Agents, agentOf(&kagent[k][i], k[1], pods))
		}
	}
	byName := map[string]*corev1.Service{}
	for i := range services {
		s := &services[i]
		byName[s.Name] = s
		field, named := mcpField(s), pisteur.ConnectorNaming(inv, s.Name, ns)
		if field == "" && named == "" {
			continue
		}
		inv.MCPServers = append(inv.MCPServers, pisteur.MCPServer{
			Ref:   v1alpha1.ObjectReference{Kind: objService[1], Namespace: ns, Name: s.Name},
			Field: field, Connector: named, Pods: selectedPods(s, pods),
		})
	}
	named := pisteur.ConnectorServices(inv)
	for _, o := range kagent[objRemoteMCPServer] {
		raw, _, _ := unstructured.NestedString(o.Object, "spec", "url")
		s := pisteur.MCPServer{
			Ref: v1alpha1.ObjectReference{Group: kagentGroup, Kind: objRemoteMCPServer[1], Namespace: ns, Name: o.GetName()},
			URL: raw, Field: "spec.url", Connector: pisteur.ConnectorOf(inv, raw, named),
		}
		if svc, sns, ok := pisteur.ServiceOf(raw); ok && sns == ns {
			s.Connector = cmp.Or(s.Connector, pisteur.ConnectorNaming(inv, svc, ns))
			if byName[svc] != nil {
				s.Pods = selectedPods(byName[svc], pods)
			}
		}
		inv.MCPServers = append(inv.MCPServers, s)
	}
	inv.NetworkPolicies = append(inv.NetworkPolicies, policies...)
	inv.Roles = append(inv.Roles, roles...)
	inv.RoleBindings = append(inv.RoleBindings, bindings...)
	return nil
}

// readPods gets the pods the checks read: the agents', as kagent labels
// them, and those a Service of the namespace selects. Each variable's value
// is dropped as the pod is decoded (spec 17 §5.2).
func (r *Reconciler) readPods(ctx context.Context, rd *reader, ns string, kagent map[[2]string][]unstructured.Unstructured, services []corev1.Service) ([]corev1.Pod, failure, error) {
	agents := map[string]bool{}
	for _, k := range [][2]string{objAgent, objSandboxAgent} {
		for _, o := range kagent[k] {
			agents[o.GetName()] = true
		}
	}
	var selectors []labels.Selector
	for _, s := range services {
		if len(s.Spec.Selector) > 0 {
			selectors = append(selectors, labels.SelectorFromSet(s.Spec.Selector))
		}
	}
	items, f, err := rd.list(ctx, objPod, ns)
	if err != nil || f != readOK {
		return nil, f, err
	}
	var wanted []string
	for _, it := range items {
		if it.Labels == nil {
			// Which pods are an agent's or a server's is not known.
			return nil, unreachable, nil
		}
		agent := it.Labels[labelKagentApp] == kagentAppValue && agents[it.Labels[labelKagentAgent]]
		if agent || slices.ContainsFunc(selectors, func(s labels.Selector) bool { return s.Matches(labels.Set(it.Labels)) }) {
			wanted = append(wanted, it.Name)
		}
	}
	var pods []corev1.Pod
	f, err = rd.get(ctx, objPod, ns, wanted, func(raw json.RawMessage) error {
		var p corev1.Pod
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		if _, err := pisteur.StripEnvValues(&p); err != nil {
			return err
		}
		pods = append(pods, p)
		return nil
	})
	return pods, f, err
}

func selectedPods(s *corev1.Service, pods []corev1.Pod) []pisteur.Pod {
	if len(s.Spec.Selector) == 0 {
		return nil
	}
	sel := labels.SelectorFromSet(s.Spec.Selector)
	var out []pisteur.Pod
	for i := range pods {
		if sel.Matches(labels.Set(pods[i].Labels)) {
			out = append(out, pisteur.NewPod(&pods[i]))
		}
	}
	return out
}

// clusterRBAC reads the ClusterRoleBindings, then the ClusterRoles a
// binding gives an agent's or an MCP server's ServiceAccount, through the
// first connector that may: the add-on's readRBAC opt-in. Without a bound
// connector, ConnectorMissing; when each one refuses, RBACOptInMissing;
// when none answers, ConnectorUnreachable.
func clusterRBAC(ctx context.Context, readers []*reader, inv *pisteur.Inventory) error {
	for _, rd := range readers {
		reason, err := rd.clusterRBAC(ctx, inv)
		if err != nil {
			return err
		}
		if reason == "" {
			inv.ClusterRBACRead, inv.ClusterRBACReason = true, ""
			return nil
		}
		if inv.ClusterRBACReason != v1alpha1.BlindSpotRBACOptInMissing {
			inv.ClusterRBACReason = reason
		}
	}
	return nil
}

func (rd *reader) clusterRBAC(ctx context.Context, inv *pisteur.Inventory) (v1alpha1.CheckBlindSpotReason, error) {
	if rd.caller == nil {
		return v1alpha1.BlindSpotConnectorUnreachable, nil
	}
	reason := func(f failure) v1alpha1.CheckBlindSpotReason {
		if f == forbidden {
			return v1alpha1.BlindSpotRBACOptInMissing
		}
		return v1alpha1.BlindSpotConnectorUnreachable
	}
	items, f, err := rd.list(ctx, objClusterRoleBinding, "")
	if err != nil || f != readOK {
		return reason(f), err
	}
	if len(items) == 0 {
		// A cluster always has ClusterRoleBindings: an answer with none is
		// not a reading of them.
		return v1alpha1.BlindSpotConnectorUnreachable, nil
	}
	var crbs []rbacv1.ClusterRoleBinding
	if f, err := rd.get(ctx, objClusterRoleBinding, "", names(items), into(&crbs)); err != nil || f != readOK {
		return reason(f), err
	}
	inv.ClusterRoleBindings = crbs
	var roles []rbacv1.ClusterRole
	if f, err := rd.get(ctx, objClusterRole, "", pisteur.ClusterRolesNeeded(inv), into(&roles)); err != nil || f != readOK {
		inv.ClusterRoleBindings = nil
		return reason(f), err
	}
	inv.ClusterRoles = roles
	return "", nil
}
