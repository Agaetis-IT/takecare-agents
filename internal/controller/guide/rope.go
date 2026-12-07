// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/util/cert"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/apply"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/controller/ranger"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// RopeReady reasons.
const (
	ReasonRopeOff           = "RopeOff"
	ReasonRopePending       = "Pending"
	ReasonRopeRejected      = "Rejected"
	ReasonCallerUnresolved  = "CallerUnresolved"
	ReasonForeignRoute      = "ForeignRoute"
	ReasonIssuerCAMissing   = "IssuerCAMissing"
	ReasonIssuerCAInvalid   = "IssuerCAInvalid"
	ReasonPartiallyValid    = "PolicyPartiallyValid"
	ReasonBackendUnresolved = "BackendUnresolved"
	ReasonRopeRuleTooLarge  = "RopeRuleTooLarge"
)

// maxGatewayMessage bounds the gateway's own words repeated in RopeReady.
const maxGatewayMessage = 512

// RopeLabel names the Guide a Rope route and its policy belong to.
const RopeLabel = "takecare.agaetis.fr/rope"

// RopeListener is the Rope Gateway's one listener (the chart's, ADR 0027).
const RopeListener = "https"

// Rope is where the Guides' Rope routes go: the Rope Gateway, its public
// host, and the operator's Rope Service and port, the routes' backend. All
// four come from the chart; Gateway is empty without the Rope.
type Rope struct {
	Gateway string
	Host    string
	Service string
	Port    int32
}

// RouteName names a Guide's Rope route; its Bib policy adds bib.PolicySuffix.
func RouteName(g *v1alpha1.TakeCareGuide) string { return "rope-guide-" + g.Name }

// Path is a Guide's prefix on the Rope (spec 16 §11).
func Path(g *v1alpha1.TakeCareGuide) string { return "/rope/" + g.Name + "/" }

// rope resolves the Guide's audience in the approved list and renders its
// route on the Rope Gateway with the Bib's policy, policy first, so that
// the route never stands without its check (ADR 0026 §3), and the backends
// of the issuers behind a private CA before the policy that names them. It
// sets RopeReady, status.callers and status.rope.url.
func (r *Reconciler) rope(ctx context.Context, g *v1alpha1.TakeCareGuide, st *status) (time.Duration, error) {
	list, err := r.approvedList(ctx)
	if err != nil {
		return 0, err
	}
	wants := make([]bib.Want, 0, len(g.Spec.Rope.Callers)+len(g.Spec.Rope.People))
	for _, n := range g.Spec.Rope.Callers {
		wants = append(wants, bib.Want{Name: n, Kind: v1alpha1.CallerAssistant})
	}
	for _, n := range g.Spec.Rope.People {
		wants = append(wants, bib.Want{Name: n, Kind: v1alpha1.CallerPerson})
	}
	callers, entries := bib.Resolve(list, wants)
	var unresolved []string
	for _, e := range entries {
		st.callers = append(st.callers, v1alpha1.GuideCallerStatus{Name: e.Name, Kind: e.Kind, Resolution: string(e.Resolution)})
		if e.Resolution != bib.Resolved {
			unresolved = append(unresolved, fmt.Sprintf("%s (%s)", e.Name, e.Resolution))
		}
	}
	if r.Rope.Gateway == "" {
		st.set(v1alpha1.ConditionRopeReady, false, ReasonRopeOff, "no Rope Gateway: the chart's rope.enabled is off, so no caller reaches the Guide")
		return 0, r.removeRope(ctx, g)
	}
	var gateway []map[string]any
	if limit, ok, err := r.rangerLimit(ctx); err != nil {
		return 0, err
	} else if ok {
		gateway = append(gateway, limit)
	}
	rope := g.Spec.Rope.CallerLimit
	policy := bib.Policy(g.Namespace, RouteName(g), callers, bib.Limit{RequestsPerMinute: rope.RequestsPerMinute, Burst: rope.BurstOrDefault()}, gateway...)
	route := r.route(g)
	backends := bib.Backends(g.Namespace, RouteName(g), callers)
	for _, o := range append(backends, policy, route) {
		o.SetLabels(map[string]string{"app.kubernetes.io/part-of": "takecare", "app.kubernetes.io/managed-by": apply.FieldOwner, RopeLabel: g.Name})
		o.SetOwnerReferences([]metav1.OwnerReference{*metav1.NewControllerRef(g, v1alpha1.GroupVersion.WithKind(v1alpha1.KindTakeCareGuide))})
		if err := apply.Strict(ctx, r.Client, o); err != nil {
			return 0, err
		}
	}
	if err := r.pruneBackends(ctx, g, backends); err != nil {
		return 0, err
	}
	missing, invalid, err := r.issuerCAs(ctx, g.Namespace, callers)
	if err != nil {
		return 0, err
	}
	st.url = "https://" + r.Rope.Host + Path(g)
	foreign, err := r.foreignRoutes(ctx, g.Namespace)
	if err != nil {
		return 0, err
	}
	verdict, rejected, partial, backend, err := r.accepted(ctx, g)
	if err != nil {
		return 0, err
	}
	switch {
	case !bib.RuleFits(callers):
		msg := fmt.Sprintf("the Rope's caller rule for %d caller(s) is %d characters, past the gateway's cap of %d, so it refuses every call: serve fewer callers or shorter subjects",
			len(callers), utf8.RuneCountInString(bib.Expression(callers)), bib.MaxExpressionLength)
		if c := meta.FindStatusCondition(g.Status.Conditions, v1alpha1.ConditionRopeReady); c == nil || c.Reason != ReasonRopeRuleTooLarge {
			r.Recorder.Eventf(g, nil, corev1.EventTypeWarning, ReasonRopeRuleTooLarge, "Reconcile", "%s", msg)
		}
		st.set(v1alpha1.ConditionRopeReady, false, ReasonRopeRuleTooLarge, msg)
	case len(foreign) > 0:
		st.set(v1alpha1.ConditionRopeReady, false, ReasonForeignRoute, "routes not rendered for a Guide attach to the Rope Gateway, which takes the Rope's routes only (ADR 0027 §2): "+strings.Join(foreign, ", "))
	case rejected:
		st.set(v1alpha1.ConditionRopeReady, false, ReasonRopeRejected, verdict)
	case verdict != "":
		st.set(v1alpha1.ConditionRopeReady, false, ReasonRopePending, verdict)
		return requeueNotReady, nil
	case backend != "":
		st.set(v1alpha1.ConditionRopeReady, false, ReasonBackendUnresolved,
			"the gateway cannot resolve the Rope route's backend, the operator's Rope Service, so no call reaches the endpoint: "+backend)
		return requeueNotReady, nil
	case len(missing) > 0:
		st.set(v1alpha1.ConditionRopeReady, false, ReasonIssuerCAMissing, fmt.Sprintf(
			"the gateway cannot fetch the keys of these issuers, so their callers' tokens are refused: %s", strings.Join(missing, ", ")))
		return requeueNotReady, nil
	case len(invalid) > 0:
		st.set(v1alpha1.ConditionRopeReady, false, ReasonIssuerCAInvalid, fmt.Sprintf(
			"the gateway cannot use the CA of these issuers, so their callers' tokens are refused: %s", strings.Join(invalid, ", ")))
		return requeueNotReady, nil
	case partial != "":
		st.set(v1alpha1.ConditionRopeReady, false, ReasonPartiallyValid,
			"the gateway serves the Rope's Bib policy only in part, so some callers' tokens are refused (an issuer's keys not fetched yet or not fetchable, its CA not signing its host...), the others are served: "+partial)
		return requeueNotReady, nil
	case len(unresolved) > 0:
		st.set(v1alpha1.ConditionRopeReady, false, ReasonCallerUnresolved, fmt.Sprintf(
			"left out of the Rope's policy, the others are served: %s", strings.Join(unresolved, ", ")))
	default:
		st.set(v1alpha1.ConditionRopeReady, true, ReasonReady, fmt.Sprintf(
			"the Rope's route and its Bib policy are accepted by the gateway, for %d caller(s)", len(callers)))
	}
	return 0, nil
}

// route is the Guide's HTTPRoute on the Rope Gateway, to the operator's
// Rope Service: its only parent, its only backend.
func (r *Reconciler) route(g *v1alpha1.TakeCareGuide) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(routes.HTTPRouteGVK)
	u.SetNamespace(g.Namespace)
	u.SetName(RouteName(g))
	u.Object["spec"] = map[string]any{
		"parentRefs": []any{map[string]any{"group": routes.HTTPRouteGVK.Group, "kind": "Gateway", "name": r.Rope.Gateway, "sectionName": RopeListener}},
		"rules": []any{map[string]any{
			"matches":     []any{map[string]any{"path": map[string]any{"type": "PathPrefix", "value": Path(g)}}},
			"backendRefs": []any{map[string]any{"name": r.Rope.Service, "port": int64(r.Rope.Port)}},
		}},
	}
	return u
}

// accepted reads the gateway's verdict on the route and its policy: empty
// when both are Accepted at their generation, otherwise why not, and
// whether the gateway refused one. The route's ResolvedRefs False at its
// generation means the gateway cannot reach the operator's Rope Service:
// backend carries the gateway's message, made printable and bounded. A
// route without ResolvedRefs is not held back by it. An Accepted True with reason
// PartiallyValid means the gateway dropped a part it could not resolve,
// such as an issuer whose keys it cannot fetch, whose tokens it then
// refuses (agentgateway v1.7.0, PolicyConditionMap): partial carries the
// gateway's message, made printable and bounded.
func (r *Reconciler) accepted(ctx context.Context, g *v1alpha1.TakeCareGuide) (verdict string, rejected bool, partial, backend string, err error) {
	for _, o := range []struct {
		gvk                schema.GroupVersionKind
		name, list, parent string
	}{
		{routes.HTTPRouteGVK, RouteName(g), "parents", "parentRef"},
		{bib.PolicyGVK, RouteName(g) + bib.PolicySuffix, "ancestors", "ancestorRef"},
	} {
		u, err := r.read(ctx, o.gvk, g.Namespace, o.name)
		if err != nil {
			return "", false, "", "", err
		}
		if u == nil {
			return fmt.Sprintf("%s %s is not in the cache yet", o.gvk.Kind, o.name), false, "", "", nil
		}
		items, _, _ := unstructured.NestedSlice(u.Object, "status", o.list)
		found := false
		for _, it := range items {
			m, _ := it.(map[string]any)
			if name, _, _ := unstructured.NestedString(m, o.parent, "name"); name != r.Rope.Gateway && name != RouteName(g) {
				continue
			}
			conds, _, _ := unstructured.NestedSlice(m, "conditions")
			for _, c := range conds {
				cond, _ := c.(map[string]any)
				if !observed(cond, u.GetGeneration()) {
					continue
				}
				reason, _ := cond["reason"].(string)
				msg, _ := cond["message"].(string)
				if cond["type"] == "ResolvedRefs" && o.gvk == routes.HTTPRouteGVK && cond["status"] != "True" && backend == "" {
					backend = fmt.Sprintf("%s %s: %s %s", o.gvk.Kind, o.name, printable(reason), printable(msg))
				}
				if cond["type"] != "Accepted" {
					continue
				}
				if cond["status"] != "True" {
					return fmt.Sprintf("the gateway refuses %s %s: %s %s", o.gvk.Kind, o.name, printable(reason), printable(msg)), true, "", "", nil
				}
				if msg, _ := cond["message"].(string); cond["reason"] == partiallyValid && partial == "" {
					partial = fmt.Sprintf("%s %s: %s", o.gvk.Kind, o.name, printable(msg))
				}
				found = true
			}
		}
		if !found {
			return fmt.Sprintf("the gateway has not accepted %s %s yet", o.gvk.Kind, o.name), false, "", "", nil
		}
	}
	return "", false, partial, backend, nil
}

// partiallyValid is agentgateway's reason for a policy accepted in part
// (PolicyReasonPartiallyValid).
const partiallyValid = "PartiallyValid"

// printable folds a message the gateway wrote onto one line, without
// control or format characters, and bounds it: agentgateway joins its
// errors with line breaks, and they may quote what a manifest holds.
func printable(s string) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			if unicode.IsSpace(r) {
				return ' '
			}
			return -1
		}
		return r
	}, s)), " ")
	if r := []rune(s); len(r) > maxGatewayMessage {
		s = string(r[:maxGatewayMessage]) + "..."
	}
	return s
}

// read finds one object of the namespace by listing it: the client does
// not cache unstructured objects, so a get would go to the API server,
// and the operator's rights on HTTPRoutes are list, watch, create, patch
// and delete, without get (internal/routes). Nil when it is not there.
func (r *Reconciler) read(ctx context.Context, gvk schema.GroupVersionKind, namespace, name string) (*unstructured.Unstructured, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
	if err := r.List(ctx, list, client.InNamespace(namespace)); err != nil {
		return nil, fmt.Errorf("list %s: %w", gvk.Kind, err)
	}
	for i := range list.Items {
		if list.Items[i].GetName() == name {
			return &list.Items[i], nil
		}
	}
	return nil, nil
}

func observed(cond map[string]any, generation int64) bool {
	switch v := cond["observedGeneration"].(type) {
	case int64:
		return v == generation
	case float64:
		return int64(v) == generation
	}
	return false
}

// foreignRoutes names the HTTPRoutes of the namespace that attach to the
// Rope Gateway and are not a Guide's Rope route.
func (r *Reconciler) foreignRoutes(ctx context.Context, namespace string) ([]string, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(routes.HTTPRouteGVK.GroupVersion().WithKind("HTTPRouteList"))
	if err := r.List(ctx, list, client.InNamespace(namespace)); err != nil {
		return nil, fmt.Errorf("list the routes: %w", err)
	}
	var out []string
	for i := range list.Items {
		u := &list.Items[i]
		if ctrlRef := metav1.GetControllerOfNoCopy(u); u.GetLabels()[RopeLabel] != "" && ctrlRef != nil && ctrlRef.Kind == v1alpha1.KindTakeCareGuide {
			continue
		}
		parents, _, _ := unstructured.NestedSlice(u.Object, "spec", "parentRefs")
		if slices.ContainsFunc(parents, func(p any) bool {
			m, _ := p.(map[string]any)
			ns, _ := m["namespace"].(string)
			return m["name"] == r.Rope.Gateway && (ns == "" || ns == r.OperatorNamespace)
		}) {
			out = append(out, u.GetName())
		}
	}
	slices.Sort(out)
	return out, nil
}

// rangerLimit is the Ranger's request limit on the Rope Gateway, which the
// Bib's policy repeats: a route's limit replaces the Gateway's (G2).
func (r *Reconciler) rangerLimit(ctx context.Context) (map[string]any, bool, error) {
	var list v1alpha1.TakeCareRangerList
	if err := r.List(ctx, &list); err != nil {
		return nil, false, fmt.Errorf("list the Rangers: %w", err)
	}
	for i := range list.Items {
		if list.Items[i].Name == "main" {
			limit, ok := ranger.RopeRequestLimit(&list.Items[i])
			return limit, ok, nil
		}
	}
	return nil, false, nil
}

// approvedList is the list named main, nil when there is none.
func (r *Reconciler) approvedList(ctx context.Context) (*v1alpha1.TakeCareApprovedList, error) {
	var l v1alpha1.TakeCareApprovedList
	if err := r.Get(ctx, client.ObjectKey{Name: bib.ListName}, &l); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("get the approved list: %w", err)
	}
	return &l, nil
}

// issuerCAs names the issuers the callers use whose caConfigMap is not in
// the namespace, or holds no CA bundle under bib.CAKey (missing), and
// those whose bundle is not PEM certificates (invalid), checked as
// agentgateway v1.7.0 checks it (cacert.Resolve: cert.ParseCertsPEM). The
// ConfigMap is read by name, uncached (the operator does not watch
// ConfigMaps): a Guide that names one is read again until it is right.
func (r *Reconciler) issuerCAs(ctx context.Context, namespace string, callers []bib.Caller) (missing, invalid []string, err error) {
	reader := r.Reader
	if reader == nil {
		reader = r.Client
	}
	seen := map[string]bool{}
	for _, c := range callers {
		i := c.Issuer
		if i.CAConfigMap == "" || seen[i.Name] {
			continue
		}
		seen[i.Name] = true
		var cm corev1.ConfigMap
		switch err := reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: i.CAConfigMap}, &cm); {
		case apierrors.IsNotFound(err):
			missing = append(missing, fmt.Sprintf("%s (ConfigMap %s not found)", i.Name, i.CAConfigMap))
		case err != nil:
			return nil, nil, fmt.Errorf("get the CA ConfigMap %s of issuer %s: %w", i.CAConfigMap, i.Name, err)
		case strings.TrimSpace(cm.Data[bib.CAKey]) == "":
			missing = append(missing, fmt.Sprintf("%s (ConfigMap %s has no %s)", i.Name, i.CAConfigMap, bib.CAKey))
		default:
			if _, perr := cert.ParseCertsPEM([]byte(cm.Data[bib.CAKey])); perr != nil {
				invalid = append(invalid, fmt.Sprintf("%s (ConfigMap %s: %s is not PEM certificates)", i.Name, i.CAConfigMap, bib.CAKey))
			}
		}
	}
	slices.Sort(missing)
	slices.Sort(invalid)
	return missing, invalid, nil
}

// pruneBackends deletes the Guide's Bib backends it no longer renders,
// once the policy that named them is applied.
func (r *Reconciler) pruneBackends(ctx context.Context, g *v1alpha1.TakeCareGuide, keep []*unstructured.Unstructured) error {
	wanted := map[string]bool{}
	for _, b := range keep {
		wanted[b.GetName()] = true
	}
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(bib.BackendGVK.GroupVersion().WithKind(bib.BackendGVK.Kind + "List"))
	if err := r.List(ctx, list, client.InNamespace(g.Namespace), client.MatchingLabels{RopeLabel: g.Name}); err != nil {
		return fmt.Errorf("list the Bib's backends: %w", err)
	}
	for i := range list.Items {
		u := &list.Items[i]
		ctl := metav1.GetControllerOfNoCopy(u)
		if wanted[u.GetName()] || ctl == nil || ctl.Kind != v1alpha1.KindTakeCareGuide || ctl.UID != g.UID {
			continue
		}
		if err := r.Delete(ctx, u); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete %s %s: %w", bib.BackendGVK.Kind, u.GetName(), err)
		}
	}
	return nil
}

// removeRope deletes the Guide's Rope route, then its policy, then its
// backends: the route never stands without its check, nor the policy
// without the backends it names.
func (r *Reconciler) removeRope(ctx context.Context, g *v1alpha1.TakeCareGuide) error {
	for _, o := range []struct {
		gvk  schema.GroupVersionKind
		name string
	}{{routes.HTTPRouteGVK, RouteName(g)}, {bib.PolicyGVK, RouteName(g) + bib.PolicySuffix}} {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(o.gvk)
		u.SetNamespace(g.Namespace)
		u.SetName(o.name)
		if err := r.Delete(ctx, u); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete %s %s: %w", o.gvk.Kind, o.name, err)
		}
	}
	return r.pruneBackends(ctx, g, nil)
}
