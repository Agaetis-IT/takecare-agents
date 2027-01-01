// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package connector reconciles the TakeCareConnector (spec 05, ADR 0008):
// the gateway's MCP backend for each connector, the discovery and
// classification of its tools, and, for cluster connectors, two checks the
// operator can make without any right on the customer's resources: that the
// add-on's ServiceAccount holds nothing the read-only guard forbids
// (SubjectAccessReviews), and that the server's API discovery sees every
// declared resource kind (a read probe through the server).
package connector

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	appsv1 "k8s.io/api/apps/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/recorder"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/apply"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/guard"
	"github.com/agaetis-it/takecare-agents/internal/kubeview"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/usage"
)

// Discovery cadence (spec 05) and the minimum delay between two restarts of
// an add-on whose discovery cache is stale.
const (
	DiscoveryInterval = 10 * time.Minute
	RestartCooldown   = 5 * time.Minute
	requeueNotReady   = 30 * time.Second
	restartAnnotation = "takecare.agaetis.fr/restarted-at"
)

// Condition types specific to connectors, next to the shared ones.
const (
	ConditionBackendAccepted   = "BackendAccepted"
	ConditionReadOnlyGuard     = "ReadOnlyGuard"
	ConditionResourcesListable = "ResourcesListable"
)

// Condition reasons.
const (
	ReasonReady                 = "Ready"
	ReasonNotReady              = "NotReady"
	ReasonUnreachable           = "Unreachable"
	ReasonDiscovered            = "Discovered"
	ReasonNotApplicable         = "NotApplicable"
	ReasonBackendPending        = "BackendPending"
	ReasonBackendRefused        = "BackendRefused"
	ReasonAddonMissing          = "AddonMissing"
	ReasonNoReadyEndpoint       = "NoReadyEndpoint"
	ReasonSecretMissing         = "SecretMissing"
	ReasonReadOnlyGuardViolated = "ReadOnlyGuardViolated"
	ReasonRBACMissing           = "RBACMissing"
	ReasonCRDNotInstalled       = "CRDNotInstalled"
	ReasonServerRestarted       = "ServerRestarted"
	ReasonStaleDiscovery        = "StaleDiscovery"
	ReasonProbeFailed           = "ProbeFailed"
	ReasonNotListable           = "NotListable"
	ReasonToolClassChanged      = "ToolClassChanged"
	ReasonStatusRefused         = "StatusRefused"
)

// Labels and names the chart and the controller agree on.
const (
	addonLabel      = "takecare.agaetis.fr/addon"
	addonNamePrefix = "takecare-addon-"
	// restartableAddon is the one add-on the operator may roll: its
	// Role patches the Deployment takecare-addon-kubernetes by name.
	restartableAddon    = "kubernetes"
	addonPort           = 8080
	addonPath           = "/mcp"
	agentgatewayGroup   = "agentgateway.dev"
	agentgatewayVersion = "v1alpha1"
)

var backendGVK = schema.GroupVersionKind{Group: agentgatewayGroup, Version: agentgatewayVersion, Kind: "AgentgatewayBackend"}

// Lister lists and calls a connector's tools: internal/mcp in production.
type Lister interface {
	ListTools(ctx context.Context, ep mcp.Endpoint) ([]mcp.Tool, error)
	Call(ctx context.Context, ep mcp.Endpoint, tool string, args map[string]any) (mcp.Result, error)
}

// Rights are Roles in the operator namespace (connectors, add-on
// Deployments, Secrets of url connectors, the generated backends) plus the
// cluster-scoped reads the checks need: SubjectAccessReviews (no right on
// the customer's resources: the API answers whether the add-on's
// ServiceAccount may act) and CRD metadata (definitions, not data). A
// connector owns its backend with blockOwnerDeletion set, which the
// OwnerReferencesPermissionEnforcement admission plugin (on in OpenShift)
// allows only with update on the connector's finalizers. Deployments are
// read in the namespace (the add-ons', and every pod template's Secrets
// for the deny set of ADR 0037), and patched by name only: the kubernetes
// add-on, the one server restartAddon rolls.
//
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecareconnectors,verbs=get;list;watch,namespace=takecare-system
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecareconnectors/status,verbs=update,namespace=takecare-system
// +kubebuilder:rbac:groups=takecare.agaetis.fr,resources=takecareconnectors/finalizers,verbs=update,namespace=takecare-system
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch,namespace=takecare-system
// +kubebuilder:rbac:groups=apps,resources=deployments,resourceNames=takecare-addon-kubernetes,verbs=patch,namespace=takecare-system
// +kubebuilder:rbac:groups=discovery.k8s.io,resources=endpointslices,verbs=list;watch,namespace=takecare-system
// +kubebuilder:rbac:groups=authorization.k8s.io,resources=subjectaccessreviews,verbs=create
// +kubebuilder:rbac:groups=apiextensions.k8s.io,resources=customresourcedefinitions,verbs=list;watch

// Reconciler reconciles TakeCareConnectors.
type Reconciler struct {
	client.Client
	Recorder          recorder.EventRecorder
	OperatorNamespace string
	MCP               Lister
	// HTTP reads the map add-on's /statusz.
	HTTP *http.Client
	// AlertsTokenSecret names the alert intake's token Secret (the
	// --alerts-token-secret flag); empty: DefaultAlertsTokenSecret.
	AlertsTokenSecret string
	// CABundle is the chart's CA bundle, which a url connector's https
	// backend trusts; empty: the system's roots.
	CABundle CARef
	// Now is replaceable in tests.
	Now func() time.Time
	// Requeue, when set, replaces every requeue delay (nextRound). Secrets
	// are read by name and not watched (spec 02 §3): a new or rotated one is
	// seen at the next requeue, which tests shorten with it.
	Requeue time.Duration

	mu sync.Mutex
	// clients holds each remote cluster connector's client (ADR 0016).
	clients map[types.NamespacedName]cachedClient
	// unpinned holds, for each Ready connector whose tool set is not
	// pinned, since when: nextRound spaces its retries with it. A restart
	// of the operator starts them over.
	unpinned map[types.NamespacedName]unpinned
}

// unpinned is when a connector's rounds, at one generation of its spec,
// first ended with no digest for each reason worth a retry; zero: not since
// it was last pinned or not Ready. The UID tells a connector deleted and
// created again under its name with no round between: its generation starts
// at 1 again.
type unpinned struct {
	uid            types.UID
	generation     int64
	failed, varied time.Time
}

// Reconcile computes the connector's state from its spec and the server it
// names, and reports it; it never assumes what a previous run did.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	var c v1alpha1.TakeCareConnector
	if err := r.Get(ctx, req.NamespacedName, &c); err != nil {
		if apierrors.IsNotFound(err) {
			r.mu.Lock()
			delete(r.clients, req.NamespacedName)
			delete(r.unpinned, req.NamespacedName)
			r.mu.Unlock()
		}
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	st := &status{uid: c.UID, generation: c.Generation, conditions: c.Status.Conditions, before: slices.Clone(c.Status.Conditions)}
	mapBefore := meta.FindStatusCondition(c.Status.Conditions, ConditionMapCurrent).DeepCopy()
	// Read before st.set, which updates the conditions in place.
	wasReady := meta.IsStatusConditionTrue(c.Status.Conditions, v1alpha1.ConditionReady)
	reasonBefore := ""
	if before := meta.FindStatusCondition(c.Status.Conditions, v1alpha1.ConditionReady); before != nil {
		reasonBefore = before.Reason
	}

	ep, err := r.exposed(ctx, &c, st)
	if err != nil {
		return ctrl.Result{}, err
	}
	if ep != nil {
		r.discover(ctx, &c, st, *ep)
		switch {
		case slices.Contains(c.Spec.Types, v1alpha1.ConnectorCluster):
			if err := r.readOnlyGuard(ctx, &c, st, ep.HTTP); err != nil {
				return ctrl.Result{}, err
			}
			if err := r.resourcesListable(ctx, &c, st, *ep); err != nil {
				return ctrl.Result{}, err
			}
		case c.Spec.MCP.Addon != "":
			// Every add-on runs with a ServiceAccount the chart binds: the
			// guard checks it too, in the release namespace and at the
			// cluster scope, though it reads no workload.
			if err := r.addonGuard(ctx, &c, st); err != nil {
				return ctrl.Result{}, err
			}
			st.set(ConditionResourcesListable, true, ReasonNotApplicable, "not a cluster connector")
		default:
			st.set(ConditionReadOnlyGuard, true, ReasonNotApplicable, "not a cluster connector")
			st.set(ConditionResourcesListable, true, ReasonNotApplicable, "not a cluster connector")
		}
	} else {
		st.set(v1alpha1.ConditionToolsPinned, false, ReasonNotReady, "not evaluated: the connector's endpoint is not usable")
	}
	r.mapCurrent(ctx, &c, st)
	for _, t := range []string{v1alpha1.ConditionReachable, v1alpha1.ConditionToolsDiscovered, ConditionBackendAccepted, ConditionReadOnlyGuard, ConditionResourcesListable} {
		if _, found := st.get(t); !found {
			st.set(t, false, ReasonNotReady, "not evaluated: the connector's endpoint is not usable")
		}
	}
	ready := st.allTrue(v1alpha1.ConditionReachable, v1alpha1.ConditionToolsDiscovered, ConditionBackendAccepted, ConditionReadOnlyGuard, ConditionResourcesListable)
	taken := ""
	if c.Spec.Cluster != nil {
		if taken, err = r.nameTaken(ctx, &c); err != nil {
			return ctrl.Result{}, err
		}
	}
	refused, err := r.alertTokenRefused(ctx, &c)
	if err != nil {
		return ctrl.Result{}, err
	}
	reach, _ := st.get(v1alpha1.ConditionReachable)
	switch {
	case taken != "":
		ready = false
		st.set(v1alpha1.ConditionReady, false, ReasonClusterNameTaken, fmt.Sprintf("the cluster name %s is registered by the connector %s, which came first", c.Spec.Cluster.Name, taken))
	case refused != "":
		ready = false
		st.set(v1alpha1.ConditionReady, false, ReasonAlertTokenNotAllowed, refused)
	case reach != nil && reach.Reason == ReasonSecretNotAllowed:
		st.set(v1alpha1.ConditionReady, false, ReasonSecretNotAllowed, reach.Message)
	case ready:
		st.set(v1alpha1.ConditionReady, true, ReasonReady, fmt.Sprintf("%d tool(s) classified, server reachable, backend accepted", len(st.tools)))
	default:
		st.set(v1alpha1.ConditionReady, false, ReasonNotReady, st.firstFalse(v1alpha1.ConditionReachable, v1alpha1.ConditionToolsDiscovered, ConditionBackendAccepted, ConditionReadOnlyGuard, ConditionResourcesListable))
	}
	if err := r.writeStatus(ctx, &c, st); err != nil {
		return ctrl.Result{}, err
	}
	ready = ready && st.allTrue(v1alpha1.ConditionReady) // not when only a short status was accepted
	// A refused Secret is said once, even on a connector never Ready.
	refusal := st.readyReason() == ReasonSecretNotAllowed || st.readyReason() == ReasonAlertTokenNotAllowed
	if ready != wasReady || (refusal && st.readyReason() != reasonBefore) {
		kind := corev1.EventTypeNormal
		if !ready {
			kind = corev1.EventTypeWarning
		}
		r.Recorder.Eventf(&c, nil, kind, st.readyReason(), "Reconcile", "%s", st.readyMessage())
	}
	r.mapEvent(&c, mapBefore, st)
	logger.V(1).Info("reconciled", "ready", ready, "tools", len(st.tools))
	next := r.nextRound(req.NamespacedName, st, ready)
	if r.Requeue > 0 {
		next = r.Requeue
	}
	return ctrl.Result{RequeueAfter: next}, nil
}

// exposed is the connector's endpoint once its gateway backend is applied;
// nil, said in st, when either cannot be as the spec is written. An error is
// one that may pass: returned, it leaves the last status until the retry.
func (r *Reconciler) exposed(ctx context.Context, c *v1alpha1.TakeCareConnector, st *status) (*mcp.Endpoint, error) {
	ep, err := r.endpoint(ctx, c, st)
	if err != nil {
		return nil, err
	}
	if ep == nil {
		return nil, r.withoutFormerBackend(ctx, c, st)
	}
	err = r.applyBackend(ctx, c, st)
	if refusedForGood(err) {
		// The last backend may hold another address, which the spec has left.
		if err := r.deleteBackend(ctx, c); err != nil {
			return nil, err
		}
		why := "the API server refused the gateway backend: " + refusedFields(err)
		log.FromContext(ctx).Error(nil, why) // never err: it quotes the values
		st.set(ConditionBackendAccepted, false, ReasonBackendRefused, why)
		st.set(v1alpha1.ConditionReachable, false, ReasonBackendRefused, "not evaluated: "+why)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return ep, nil
}

// refusedForGood says whether the API server refused an object for what it
// holds, which the same write again does not change. A missing right is not
// one: it is granted without a change of the connector.
func refusedForGood(err error) bool {
	return apierrors.IsInvalid(err) || apierrors.IsBadRequest(err) || apply.TooLarge(err)
}

// refusedFields names the fields the API server refused, and how, never their
// values: the backend's come from the connector's url, which may hold a
// credential, and the refusal's own text quotes them.
func refusedFields(err error) string {
	var refusal apierrors.APIStatus
	var fields []string
	if errors.As(err, &refusal) && refusal.Status().Details != nil {
		for _, cause := range refusal.Status().Details.Causes {
			if cause.Field != "" {
				fields = append(fields, fmt.Sprintf("%s (%s)", cause.Field, cause.Type))
			}
		}
	}
	if len(fields) == 0 {
		return "it named no field; check the connector's spec.mcp and spec.cluster"
	}
	return External(strings.Join(fields, ", "))
}

// nextRound is the delay before the connector's next discovery round: 30 s
// while it is not Ready, DiscoveryInterval once it is. A Ready connector
// whose tool set was not pinned is read again sooner (spec 18 §3.2): when
// the second session failed, after 30 s, then after as long as the failures
// have lasted, up to DiscoveryInterval; when the two sessions differed, once
// after 30 s, since a server being rolled out answers two sets for a moment.
// The delays follow the time elapsed, not the number of rounds: a round a
// watch triggers uses up no retry. The two reasons keep a time each, so that
// a server alternating between them backs off too. A name twice is the
// server's own doing: it waits for the normal round.
func (r *Reconciler) nextRound(key types.NamespacedName, st *status, ready bool) time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !ready {
		delete(r.unpinned, key)
		return requeueNotReady
	}
	reason := ""
	if c, found := st.get(v1alpha1.ConditionToolsPinned); found {
		reason = c.Reason
	}
	now := r.now()
	u := r.unpinned[key]
	if u.uid != st.uid || u.generation != st.generation {
		u = unpinned{uid: st.uid, generation: st.generation}
	}
	next := DiscoveryInterval
	switch reason {
	case ReasonUnreachable:
		if u.failed.IsZero() {
			u.failed = now
		}
		next = min(max(now.Sub(u.failed), requeueNotReady), DiscoveryInterval)
	case v1alpha1.ReasonToolsVary:
		if u.varied.IsZero() {
			u.varied = now
		}
		if now.Sub(u.varied) < requeueNotReady {
			next = requeueNotReady
		}
	case v1alpha1.ReasonToolsPinned:
		delete(r.unpinned, key)
		return next
	default:
		return next
	}
	if r.unpinned == nil {
		r.unpinned = map[types.NamespacedName]unpinned{}
	}
	r.unpinned[key] = u
	return next
}

// endpoint resolves where the operator reaches the server: the add-on's
// Service in the operator namespace, or the declared URL with its headers.
func (r *Reconciler) endpoint(ctx context.Context, c *v1alpha1.TakeCareConnector, st *status) (*mcp.Endpoint, error) {
	ep := &mcp.Endpoint{Types: c.Spec.Types, Addon: c.Spec.MCP.Addon != ""}
	switch {
	case c.Spec.MCP.Addon != "":
		name := addonNamePrefix + c.Spec.MCP.Addon
		var dep appsv1.Deployment
		if err := r.Get(ctx, client.ObjectKey{Namespace: r.OperatorNamespace, Name: name}, &dep); err != nil {
			if apierrors.IsNotFound(err) {
				st.set(v1alpha1.ConditionReachable, false, ReasonAddonMissing, fmt.Sprintf("add-on %s is not deployed (Deployment %s/%s): enable addons.%s in the chart", c.Spec.MCP.Addon, r.OperatorNamespace, name, c.Spec.MCP.Addon))
				return nil, nil
			}
			return nil, fmt.Errorf("get Deployment %s: %w", name, err)
		}
		// The pod's readiness carries what the server knows and the
		// operator cannot see: for the report server, whether Slack still
		// accepts its token. No ready endpoint is said as such, instead of
		// the connection refused the call would give.
		ready, err := r.readyEndpoints(ctx, name)
		if err != nil {
			return nil, err
		}
		if !ready {
			st.set(v1alpha1.ConditionReachable, false, ReasonNoReadyEndpoint, fmt.Sprintf("no ready endpoint for Service %s/%s: check the pod's readiness (for a report server, the Slack token: auth.test failed or the Secret is missing)", r.OperatorNamespace, name))
			return nil, nil
		}
		ep.URL = AddonURL(c.Spec.MCP.Addon, r.OperatorNamespace, addonPath)
	default:
		// Before any call, and any backend: both read the address the same way.
		at, ok := parseAddress(c.Spec.MCP.URL)
		if !ok {
			return nil, r.withoutBackend(ctx, c, st, ReasonAddressNotValid, addressNotValid)
		}
		ep.URL = at.url()
		headers, reason, problem, err := headerValues(ctx, r.Client, c)
		if err != nil {
			return nil, err
		}
		if problem != "" {
			// The gateway reads a backend's Secrets itself, and may hold what
			// it read: a Secret refused (ADR 0037), or one the API server says
			// is not there, leaves no backend naming it. A read that failed is
			// the error above: it removes nothing.
			return nil, r.withoutBackend(ctx, c, st, reason, problem)
		}
		ep.Headers = headers
		if c.Spec.Cluster != nil {
			hc, problem, missing, err := r.clusterClient(ctx, c)
			if err != nil {
				return nil, err
			}
			if missing {
				return nil, r.withoutBackend(ctx, c, st, ReasonTLSMaterialMissing, problem)
			}
			if problem != "" {
				st.set(v1alpha1.ConditionReachable, false, ReasonTLSMaterialMissing, problem)
				return nil, nil
			}
			ep.HTTP = hc
		}
	}
	return ep, nil
}

// AddonURL is a path on an add-on's Service: its MCP endpoint, the map
// server's /statusz, or its /resolve for the alert intake.
func AddonURL(addon, namespace, path string) string {
	return fmt.Sprintf("http://%s%s.%s.svc:%d%s", addonNamePrefix, addon, namespace, addonPort, path)
}

// readyEndpoints says whether a Service has at least one ready endpoint.
func (r *Reconciler) readyEndpoints(ctx context.Context, service string) (bool, error) {
	var endpointSlices discoveryv1.EndpointSliceList
	if err := r.List(ctx, &endpointSlices, client.InNamespace(r.OperatorNamespace), client.MatchingLabels{discoveryv1.LabelServiceName: service}); err != nil {
		return false, fmt.Errorf("list EndpointSlices of %s: %w", service, err)
	}
	for _, s := range endpointSlices.Items {
		for _, e := range s.Endpoints {
			if e.Conditions.Ready != nil && *e.Conditions.Ready {
				return true, nil
			}
		}
	}
	return false, nil
}

// alertTokenRefused says why a cluster connector's alert token is refused
// (ADR 0037), or "": the intake applies the same rule.
func (r *Reconciler) alertTokenRefused(ctx context.Context, c *v1alpha1.TakeCareConnector) (string, error) {
	if c.Spec.Cluster == nil || c.Spec.Cluster.AlertTokenSecretRef == nil {
		return "", nil
	}
	_, tokens, err := AlertTokens(ctx, r.Client, c.Namespace, r.AlertsTokenSecret)
	if err != nil {
		return "", err
	}
	for _, t := range tokens {
		if t.Connector == c.Name {
			return t.Refused, nil
		}
	}
	return "", nil
}

// withoutBackend says why a connector cannot be used as it is, once its
// gateway backend is removed: no agent reaches its server.
func (r *Reconciler) withoutBackend(ctx context.Context, c *v1alpha1.TakeCareConnector, st *status, reason, problem string) error {
	if err := r.deleteBackend(ctx, c); err != nil {
		return err
	}
	st.set(ConditionBackendAccepted, false, reason, "no backend: "+problem)
	st.set(v1alpha1.ConditionReachable, false, reason, problem)
	return nil
}

// withoutFormerBackend removes the gateway backend of a connector that
// cannot be called for now, when it does not hold the spec's address: the
// agents would still reach a server the spec has left. One that holds it
// stays.
func (r *Reconciler) withoutFormerBackend(ctx context.Context, c *v1alpha1.TakeCareConnector, st *status) error {
	got := &unstructured.Unstructured{}
	got.SetGroupVersionKind(backendGVK)
	if err := r.Get(ctx, client.ObjectKey{Namespace: r.OperatorNamespace, Name: "mcp-" + c.Name}, got); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("get backend of connector %s: %w", c.Name, err)
	}
	if at, ok := r.addressOf(c); ok {
		targets, _, _ := unstructured.NestedSlice(got.Object, "spec", "mcp", "targets")
		if len(targets) == 1 {
			target, _ := targets[0].(map[string]any)
			static, _ := target["static"].(map[string]any)
			if static["host"] == at.host && static["port"] == at.port && static["path"] == at.path {
				return nil
			}
		}
	}
	why, _ := st.get(v1alpha1.ConditionReachable) // set by endpoint
	return r.withoutBackend(ctx, c, st, why.Reason, why.Message)
}

// addressOf is where the gateway reaches the connector's server: the add-on's
// Service, or the declared url; false for a url that is not valid.
func (r *Reconciler) addressOf(c *v1alpha1.TakeCareConnector) (address, bool) {
	if c.Spec.MCP.Addon != "" {
		return address{
			host: fmt.Sprintf("%s%s.%s.svc.cluster.local", addonNamePrefix, c.Spec.MCP.Addon, r.OperatorNamespace),
			port: int64(addonPort), path: addonPath,
		}, true
	}
	return parseAddress(c.Spec.MCP.URL)
}

// deleteBackend removes the connector's gateway backend, if any.
func (r *Reconciler) deleteBackend(ctx context.Context, c *v1alpha1.TakeCareConnector) error {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(backendGVK)
	obj.SetName("mcp-" + c.Name)
	obj.SetNamespace(r.OperatorNamespace)
	if err := r.Delete(ctx, obj); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("delete backend of connector %s: %w", c.Name, err)
	}
	return nil
}

// applyBackend renders the gateway's MCP backend for the connector: the
// federation point the roles' routes will target (PR 4). A report connector
// gets none: its tools are never given to agents (spec 05).
func (r *Reconciler) applyBackend(ctx context.Context, c *v1alpha1.TakeCareConnector, st *status) error {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(backendGVK)
	obj.SetName("mcp-" + c.Name)
	obj.SetNamespace(r.OperatorNamespace)
	if slices.Contains(c.Spec.Types, v1alpha1.ConnectorReport) {
		if err := r.Delete(ctx, obj); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete backend of report connector %s: %w", c.Name, err)
		}
		st.set(ConditionBackendAccepted, true, ReasonNotApplicable, "report connectors are not exposed to agents")
		return nil
	}
	if len(c.Name) > v1alpha1.MaxConnectorName {
		// Stored past the bound (before the rule, or a report connector
		// given another type since): the backend's label would be refused
		// at every reconcile. No backend: the roles see it not ready.
		if err := r.Delete(ctx, obj); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete backend of connector %s: %w", c.Name, err)
		}
		st.set(ConditionBackendAccepted, false, v1alpha1.ReasonNameTooLong, v1alpha1.MessageConnectorName)
		return nil
	}
	obj.SetLabels(map[string]string{
		"app.kubernetes.io/managed-by":  apply.FieldOwner,
		"app.kubernetes.io/part-of":     "takecare",
		"takecare.agaetis.fr/connector": c.Name,
	})
	obj.SetOwnerReferences([]metav1.OwnerReference{*metav1.NewControllerRef(c, v1alpha1.GroupVersion.WithKind("TakeCareConnector"))})
	at, ok := r.addressOf(c)
	if !ok { // endpoint has refused it already
		return r.withoutBackend(ctx, c, st, ReasonAddressNotValid, addressNotValid)
	}
	spec := map[string]any{}
	static := map[string]any{"host": at.host, "port": at.port, "path": at.path, "protocol": "StreamableHTTP"}
	switch {
	case c.Spec.MCP.Addon != "":
	case c.Spec.Cluster != nil:
		// A cluster connector keeps its own backend TLS (ADR 0016): its
		// front strips any credential.
		spec["policies"] = map[string]any{"tls": backendTLS(c, at)}
	default:
		if problem := headersUnsupported(c.Spec.MCP.HeadersFrom); problem != "" {
			if err := r.Delete(ctx, obj); client.IgnoreNotFound(err) != nil {
				return fmt.Errorf("delete backend of connector %s: %w", c.Name, err)
			}
			st.set(ConditionBackendAccepted, false, ReasonHeadersUnsupported, problem)
			return nil
		}
		if policies := r.urlPolicies(c, at); policies != nil {
			static["policies"] = policies
		}
	}
	target := map[string]any{keyName: c.Name, "static": static}
	spec["mcp"] = map[string]any{"targets": []any{target}}
	obj.Object["spec"] = spec
	if err := apply.Strict(ctx, r.Client, obj); err != nil {
		return err
	}
	got := &unstructured.Unstructured{}
	got.SetGroupVersionKind(backendGVK)
	if err := r.Get(ctx, client.ObjectKeyFromObject(obj), got); err != nil {
		return fmt.Errorf("get backend %s: %w", obj.GetName(), err)
	}
	conditions, _, _ := unstructured.NestedSlice(got.Object, "status", "conditions")
	for _, item := range conditions {
		cond, ok := item.(map[string]any)
		if !ok || cond["type"] != "Accepted" {
			continue
		}
		reason, _ := cond["reason"].(string)
		message, _ := cond["message"].(string)
		st.set(ConditionBackendAccepted, cond["status"] == "True", reason, "gateway backend "+obj.GetName()+": "+External(message))
		return nil
	}
	st.set(ConditionBackendAccepted, false, ReasonBackendPending, fmt.Sprintf("gateway backend %s has no Accepted condition yet", obj.GetName()))
	return nil
}

// discover lists the tools and classifies them (spec 05): readOnlyHint true
// is read, anything else, a missing annotation included, is act;
// spec.tools[] overrides the class, a relaxation being recorded for review,
// and sets the content mark (ADR 0014 §5), which is not a class.
func (r *Reconciler) discover(ctx context.Context, c *v1alpha1.TakeCareConnector, st *status, ep mcp.Endpoint) {
	tools, err := r.MCP.ListTools(ctx, ep)
	if err != nil {
		st.set(v1alpha1.ConditionReachable, false, ReasonUnreachable, External(err.Error()))
		st.set(v1alpha1.ConditionToolsDiscovered, false, ReasonUnreachable, "tools/list failed")
		st.set(v1alpha1.ConditionToolsPinned, false, ReasonUnreachable, "tools/list failed")
		return
	}
	st.set(v1alpha1.ConditionReachable, true, ReasonReady, "tools/list succeeded"+usage.At(ep.URL))
	count := len(tools)
	digest, err := equipment.ToolSetDigest(tools)
	if slices.Contains(c.Spec.Types, v1alpha1.ConnectorReport) {
		// Never classified, never given to agents: the operator calls them.
		st.tools = nil
		st.discovered = true
		st.set(v1alpha1.ConditionToolsDiscovered, true, ReasonDiscovered, fmt.Sprintf("%d tool(s) listed; report tools are not classified", count))
		r.pin(ctx, st, ep, digest, err)
		return
	}
	overrides := map[string]v1alpha1.ToolOverride{}
	for _, o := range c.Spec.Tools {
		overrides[o.Name] = o
	}
	var statuses []v1alpha1.ToolStatus
	var changes []v1alpha1.ToolClassChange
	// A customer's server by url is not one of ours: its annotations are
	// not trusted (MCP specification, tools), its tools are act until
	// spec.tools says otherwise. An add-on and a cluster connector's front
	// are servers TakeCare ships.
	trusted := c.Spec.MCP.Addon != "" || c.Spec.Cluster != nil
	for _, t := range tools {
		class, source := v1alpha1.ToolAct, v1alpha1.ToolSourceAnnotation
		switch {
		case !trusted:
			source = v1alpha1.ToolSourceUntrusted
		case t.Annotated && t.ReadOnlyHint:
			class = v1alpha1.ToolRead
		}
		ts := v1alpha1.ToolStatus{Name: t.Name, Class: class, Source: source}
		// The tool's own digest, for the Intendant's evidence of what
		// changed between two tool sets (spec 18 §6.1); none when its
		// fields do not serialize.
		if d, err := equipment.ToolDigest(t); err == nil {
			ts.Digest = d
		}
		o := overrides[t.Name]
		if o.Class != "" && o.Class != class {
			changes = append(changes, v1alpha1.ToolClassChange{Name: t.Name, From: class, To: o.Class})
			ts.Class, ts.Source = o.Class, v1alpha1.ToolSourceOverride
		}
		if o.Content != nil {
			ts.Content = *o.Content
		}
		statuses = append(statuses, ts)
	}
	// From here on the first list is not used: a round holds one at a time.
	r.pin(ctx, st, ep, digest, err)
	if p, _ := st.get(v1alpha1.ConditionToolsPinned); p.Reason == v1alpha1.ReasonDuplicateToolName {
		// The API server refuses a status that names a tool twice, and which
		// of the two an agent would get is unknown: no tool is accepted.
		st.tools, st.overrides, st.discovered = nil, nil, true
		st.set(v1alpha1.ConditionToolsDiscovered, false, p.Reason, p.Message)
		return
	}
	// A short status holds no override to compare with: its round said them.
	last := meta.FindStatusCondition(st.before, v1alpha1.ConditionToolsDiscovered)
	said := last != nil && last.Reason == ReasonStatusRefused && last.ObservedGeneration == c.Generation
	for _, ch := range changes {
		if !said && rank(ch.To) < rank(ch.From) {
			// Relaxing a class is allowed but must be seen (spec 05).
			if !slices.ContainsFunc(c.Status.Overrides, func(o v1alpha1.ToolClassChange) bool { return o == ch }) {
				r.Recorder.Eventf(c, nil, corev1.EventTypeWarning, "ToolClassRelaxed", "Discover", "tool %s reclassified from %s to %s by spec.tools", ch.Name, ch.From, ch.To)
			}
		}
	}
	r.classChanges(c, statuses)
	st.tools, st.overrides, st.discovered = statuses, changes, true
	st.set(v1alpha1.ConditionToolsDiscovered, true, ReasonDiscovered, fmt.Sprintf("%d tool(s) classified", len(statuses)))
}

// pin computes the tool set's digest (ADR 0029, spec 18 §3.2) from the
// round's first answer, given by its digest or why it has none, and a
// second, in a session of its own: the same digest twice pins the server;
// two digests, or a name twice, leave it with no digest. A server that
// changed since the last round but answers the same twice gets its new
// digest.
func (r *Reconciler) pin(ctx context.Context, st *status, ep mcp.Endpoint, digest string, err error) {
	st.toolsDigest = ""
	if err == nil {
		var second []mcp.Tool
		if second, err = r.MCP.ListTools(ctx, ep); err != nil {
			st.set(v1alpha1.ConditionToolsPinned, false, ReasonUnreachable, "the second session's tools/list failed: "+External(err.Error()))
			return
		}
		var again string
		if again, err = equipment.ToolSetDigest(second); err == nil && again != digest {
			st.set(v1alpha1.ConditionToolsPinned, false, v1alpha1.ReasonToolsVary,
				fmt.Sprintf("two sessions of one discovery round listed two tool sets (%s, then %s): the server is not pinnable", digest, again))
			return
		}
	}
	switch {
	case errors.Is(err, equipment.ErrDuplicateToolName):
		st.set(v1alpha1.ConditionToolsPinned, false, v1alpha1.ReasonDuplicateToolName, External(err.Error())+": the server is not pinnable")
	case err != nil:
		st.set(v1alpha1.ConditionToolsPinned, false, ReasonNotReady, "the tool set has no digest: "+External(err.Error()))
	default:
		st.toolsDigest = digest
		st.set(v1alpha1.ConditionToolsPinned, true, v1alpha1.ReasonToolsPinned, "the same tool set in both sessions of the discovery round: "+digest)
	}
}

// classChanges says, once, each tool whose class changed from what the
// status last showed, other than by an override (ToolClassRelaxed says
// those): a person sees why a tool left or entered the roles' allow-lists.
func (r *Reconciler) classChanges(c *v1alpha1.TakeCareConnector, tools []v1alpha1.ToolStatus) {
	for _, t := range tools {
		i := slices.IndexFunc(c.Status.Tools, func(p v1alpha1.ToolStatus) bool { return p.Name == t.Name })
		if i < 0 || c.Status.Tools[i].Class == t.Class || t.Source == v1alpha1.ToolSourceOverride {
			continue
		}
		before := c.Status.Tools[i].Class
		if t.Source == v1alpha1.ToolSourceUntrusted {
			r.Recorder.Eventf(c, nil, corev1.EventTypeWarning, ReasonToolClassChanged, "Discover",
				"tool %s is now %s (was %s): a customer server's annotations are not trusted; list it in spec.tools with class read to give it to roles below Expert", t.Name, t.Class, before)
			continue
		}
		r.Recorder.Eventf(c, nil, corev1.EventTypeNormal, ReasonToolClassChanged, "Discover", "tool %s is now %s (was %s), from the server's annotations", t.Name, t.Class, before)
	}
}

// readTools lists the tools discovery classed read, for the client's lock.
func (s *status) readTools() map[string]bool {
	out := map[string]bool{}
	for _, t := range s.tools {
		if t.Class == v1alpha1.ToolRead {
			out[t.Name] = true
		}
	}
	return out
}

func rank(c v1alpha1.ToolClass) int {
	switch c {
	case v1alpha1.ToolRead:
		return 0
	case v1alpha1.ToolPropose:
		return 1
	default:
		return 2
	}
}

// readOnlyGuard asks the authorization API, for the add-on's ServiceAccount
// (spec.mcp.addon) in every declared namespace and at the cluster scope,
// whether it may do what the read-only guard forbids, and whether it may
// read pods at all.
func (r *Reconciler) readOnlyGuard(ctx context.Context, c *v1alpha1.TakeCareConnector, st *status, remote *http.Client) error {
	if c.Spec.Cluster != nil {
		r.remoteGuard(ctx, c, remote, st)
		return nil
	}
	if c.Spec.MCP.Addon == "" {
		st.set(ConditionReadOnlyGuard, true, ReasonNotApplicable, "a connector by url has no ServiceAccount to check")
		return nil
	}
	sa := fmt.Sprintf("system:serviceaccount:%s:%s%s", r.OperatorNamespace, addonNamePrefix, c.Spec.MCP.Addon)
	namespaces := make([]string, 0, len(c.Spec.Kubernetes.Namespaces))
	for _, ns := range c.Spec.Kubernetes.Namespaces {
		namespaces = append(namespaces, string(ns))
	}
	v, err := guard.Check(ctx, func(ctx context.Context, ns, group, resource, subresource, verb string) (bool, error) {
		return r.can(ctx, sa, ns, group, resource, subresource, verb)
	}, namespaces)
	if err != nil {
		return err
	}
	violations, missing := v.Violations, v.Missing
	switch {
	case len(violations) > 0:
		st.set(ConditionReadOnlyGuard, false, ReasonReadOnlyGuardViolated, fmt.Sprintf("the ServiceAccount %s may %s: the read-only guard forbids it (spec 04)", sa, strings.Join(violations, ", ")))
	case len(missing) > 0:
		st.set(ConditionReadOnlyGuard, false, ReasonRBACMissing, fmt.Sprintf("the ServiceAccount %s cannot %s: the add-on's Roles do not cover spec.kubernetes.namespaces", sa, strings.Join(missing, ", ")))
	default:
		st.set(ConditionReadOnlyGuard, true, ReasonReady, fmt.Sprintf("%s holds nothing the read-only guard forbids in %d namespace(s) and at the cluster scope (sampled)", sa, len(namespaces)))
	}
	return nil
}

// addonGuard asks, for the ServiceAccount of an add-on that is not a
// cluster connector, whether it may do what the read-only guard forbids,
// in the release namespace and at the cluster scope. Such an add-on needs
// no right on workloads: nothing is required of it.
func (r *Reconciler) addonGuard(ctx context.Context, c *v1alpha1.TakeCareConnector, st *status) error {
	sa := fmt.Sprintf("system:serviceaccount:%s:%s%s", r.OperatorNamespace, addonNamePrefix, c.Spec.MCP.Addon)
	v, err := guard.CheckForbidden(ctx, func(ctx context.Context, ns, group, resource, subresource, verb string) (bool, error) {
		return r.can(ctx, sa, ns, group, resource, subresource, verb)
	}, []string{r.OperatorNamespace})
	if err != nil {
		return err
	}
	if len(v.Violations) > 0 {
		st.set(ConditionReadOnlyGuard, false, ReasonReadOnlyGuardViolated, fmt.Sprintf("the ServiceAccount %s may %s: the read-only guard forbids it (spec 04)", sa, strings.Join(v.Violations, ", ")))
		return nil
	}
	st.set(ConditionReadOnlyGuard, true, ReasonReady, fmt.Sprintf("%s holds nothing the read-only guard forbids in %s and at the cluster scope (sampled)", sa, r.OperatorNamespace))
	return nil
}

func (r *Reconciler) can(ctx context.Context, user, namespace, group, resource, subresource, verb string) (bool, error) {
	sar := &authorizationv1.SubjectAccessReview{Spec: authorizationv1.SubjectAccessReviewSpec{
		User: user,
		ResourceAttributes: &authorizationv1.ResourceAttributes{
			Namespace: namespace, Group: group, Resource: resource, Subresource: subresource, Verb: verb,
		},
	}}
	if err := r.Create(ctx, sar); err != nil {
		return false, fmt.Errorf("subject access review for %s: %w", user, err)
	}
	return sar.Status.Allowed, nil
}

// resourcesListable checks that the server's API discovery sees each
// declared extra resource, and Karpenter's NodePools with readNodePools
// (the kubernetes add-on caches discovery at startup, spec 05): a CRD that
// is not installed is reported, not retried; one that exists but the server
// does not see restarts the server, at most once per RestartCooldown. Any
// other error answer is reported: the resource is not listable.
func (r *Reconciler) resourcesListable(ctx context.Context, c *v1alpha1.TakeCareConnector, st *status, ep mcp.Endpoint) error {
	if c.Spec.MCP.Addon == "" {
		st.set(ConditionResourcesListable, true, ReasonNotApplicable, "a customer's server is not probed (its tools are unknown and it would not be restarted)")
		return nil
	}
	var declared []v1alpha1.ResourceRef
	if k := c.Spec.Kubernetes; k != nil {
		declared = slices.Clone(k.ExtraResources)
		if k.ReadNodePools {
			declared = append(declared, nodePools)
		}
	}
	if len(declared) == 0 {
		st.set(ConditionResourcesListable, true, ReasonNotApplicable, "no extra resource declared")
		return nil
	}
	ep.ReadTools = st.readTools()
	// Said, not returned: the rest of the status is still written.
	unreadable := func(res v1alpha1.ResourceRef, err error) {
		log.FromContext(ctx).Error(err, "declared resource not confirmed", "resource", resourceName(res))
		st.set(ConditionResourcesListable, false, ReasonProbeFailed, fmt.Sprintf("the API discovery of %s could not be read", resourceName(res)))
	}
	var notInstalled, notSeen, notListed []string
	for _, res := range declared {
		// The real kind and version come from the API server's discovery
		// through the manager's REST mapper (no right needed): a plural
		// alone does not give the kind (dbproxies is DBProxy).
		gvk, err := r.RESTMapper().KindFor(schema.GroupVersionResource{Group: res.Group, Resource: res.Resource})
		if err != nil {
			if meta.IsNoMatchError(err) {
				notInstalled = append(notInstalled, resourceName(res))
				continue
			}
			unreadable(res, fmt.Errorf("resolve kind of %s: %w", resourceName(res), err))
			return nil
		}
		args := map[string]any{"apiVersion": gvk.GroupVersion().String(), keyKind: gvk.Kind}
		if res != nodePools { // cluster-scoped
			args["namespace"] = string(c.Spec.Kubernetes.Namespaces[0])
		}
		result, err := r.MCP.Call(ctx, ep, mcp.ProbeTool, args)
		if err != nil {
			st.set(ConditionResourcesListable, false, ReasonProbeFailed, fmt.Sprintf("probe %s for %s: %v", mcp.ProbeTool, res.Resource, err))
			return nil
		}
		if !result.IsError {
			continue
		}
		served, err := r.stillServed(res)
		switch {
		case err != nil:
			unreadable(res, err)
			return nil
		case !served:
			notInstalled = append(notInstalled, resourceName(res))
		case strings.Contains(result.Text, "no matches for kind"):
			notSeen = append(notSeen, res.Resource)
		default:
			notListed = append(notListed, resourceName(res))
		}
	}
	switch {
	case len(notSeen) > 0 && c.Spec.MCP.Addon != restartableAddon:
		st.set(ConditionResourcesListable, false, ReasonStaleDiscovery, fmt.Sprintf(
			"the server does not see %s although the CRD exists (stale API discovery); the operator restarts only the %s add-on: restart Deployment %s to refresh it",
			strings.Join(notSeen, ", "), restartableAddon, addonNamePrefix+c.Spec.MCP.Addon))
	case len(notSeen) > 0:
		restarted, err := r.restartAddon(ctx, c)
		if err != nil {
			return err
		}
		msg := fmt.Sprintf("the server does not see %s although the CRD exists (stale API discovery)", strings.Join(notSeen, ", "))
		if restarted {
			msg += "; the add-on was restarted to refresh it"
		} else {
			msg += "; restarted less than " + RestartCooldown.String() + " ago, waiting"
		}
		st.set(ConditionResourcesListable, false, ReasonServerRestarted, msg)
	case len(notInstalled) > 0:
		st.set(ConditionResourcesListable, false, ReasonCRDNotInstalled, fmt.Sprintf("extraResources or readNodePools name CRDs that are not installed: %s", strings.Join(notInstalled, ", ")))
	case len(notListed) > 0:
		// Fixed words: the server's text is not ours to show.
		st.set(ConditionResourcesListable, false, ReasonNotListable, fmt.Sprintf(
			"the server answers with an error when it lists %s: check that the add-on's ServiceAccount may list it, or see the add-on's logs", strings.Join(notListed, ", ")))
	default:
		st.set(ConditionResourcesListable, true, ReasonReady, fmt.Sprintf("%d extra resource(s) listable through the server", len(declared)))
	}
	return nil
}

// stillServed asks the API server again whether it serves a resource. The
// REST mapper keeps what it saw, so a CRD removed since still has its kind
// there; a name that it does not hold makes it read the group's versions
// afresh, and forget those that are gone.
func (r *Reconciler) stillServed(res v1alpha1.ResourceRef) (bool, error) {
	for _, name := range []string{"-", res.Resource} { // no resource is named "-"
		_, err := r.RESTMapper().KindFor(schema.GroupVersionResource{Group: res.Group, Resource: name})
		switch {
		case err == nil:
			return true, nil
		case !meta.IsNoMatchError(err):
			return false, fmt.Errorf("read the API discovery of %s again: %w", resourceName(res), err)
		}
	}
	return false, nil
}

// nodePools is the resource readNodePools declares (spec 19 §4.1).
var nodePools = v1alpha1.ResourceRef{Group: "karpenter.sh", Resource: "nodepools"}

// restartAddon rolls the add-on's Deployment, at most once per cooldown.
func (r *Reconciler) restartAddon(ctx context.Context, c *v1alpha1.TakeCareConnector) (bool, error) {
	name := addonNamePrefix + c.Spec.MCP.Addon
	var dep appsv1.Deployment
	if err := r.Get(ctx, client.ObjectKey{Namespace: r.OperatorNamespace, Name: name}, &dep); err != nil {
		return false, fmt.Errorf("get Deployment %s: %w", name, err)
	}
	now := r.now()
	if last, err := time.Parse(time.RFC3339, dep.Spec.Template.Annotations[restartAnnotation]); err == nil && now.Sub(last) < RestartCooldown {
		return false, nil
	}
	patch := client.MergeFrom(dep.DeepCopy())
	if dep.Spec.Template.Annotations == nil {
		dep.Spec.Template.Annotations = map[string]string{}
	}
	dep.Spec.Template.Annotations[restartAnnotation] = now.UTC().Format(time.RFC3339)
	if err := r.Patch(ctx, &dep, patch); err != nil {
		return false, fmt.Errorf("restart Deployment %s: %w", name, err)
	}
	r.Recorder.Eventf(c, nil, corev1.EventTypeNormal, ReasonServerRestarted, "Discover", "add-on %s restarted: its API discovery did not see a declared resource", c.Spec.MCP.Addon)
	return true, nil
}

func (r *Reconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func resourceName(res v1alpha1.ResourceRef) string {
	if res.Group == "" {
		return res.Resource
	}
	return res.Resource + "." + res.Group
}

func (r *Reconciler) writeStatus(ctx context.Context, c *v1alpha1.TakeCareConnector, st *status) error {
	c.Status.ObservedGeneration = c.Generation
	if st.discovered {
		c.Status.Tools = st.tools
		c.Status.Overrides = st.overrides
		c.Status.ToolCount = int32(len(st.tools)) //nolint:gosec // bounded by the tool list
		now := metav1.NewTime(r.now())
		c.Status.LastDiscovery = &now
	}
	c.Status.Conditions = st.conditions
	c.Status.ToolsDigest = st.toolsDigest
	if st.mapRevision != "" {
		c.Status.MapRevision = st.mapRevision
	}
	err := r.Status().Update(ctx, c)
	if apply.TooLarge(err) || apierrors.IsInvalid(err) {
		// Left in place, the last status would keep the last tool set
		// accepted: a short one replaces it, with no tool and no digest.
		log.FromContext(ctx).Info("the connector's status was refused, a short one is written", "connector", c.Name, "invalid", apierrors.IsInvalid(err))
		st.tools, st.overrides, st.toolsDigest = nil, nil, ""
		for i := range st.conditions {
			st.conditions[i].Message = External(st.conditions[i].Message)
		}
		for _, t := range []string{v1alpha1.ConditionToolsDiscovered, v1alpha1.ConditionToolsPinned, v1alpha1.ConditionReady} {
			st.set(t, false, ReasonStatusRefused, statusRefused)
		}
		// This round set some True, then False: they are as they were.
		for i := range st.conditions {
			now := &st.conditions[i]
			if was := meta.FindStatusCondition(st.before, now.Type); was != nil && was.Status == now.Status {
				now.LastTransitionTime = was.LastTransitionTime
			}
		}
		c.Status.Tools, c.Status.Overrides, c.Status.ToolCount, c.Status.ToolsDigest = nil, nil, 0, ""
		c.Status.Conditions = st.conditions
		err = r.Status().Update(ctx, c)
	}
	if err != nil {
		return fmt.Errorf("update status of connector %s: %w", c.Name, err)
	}
	return nil
}

// statusRefused is what a short status says.
const statusRefused = "the API server refused the connector's status, too large or invalid, so no tool is accepted: " +
	"make the server list fewer tools, or shorten spec.tools; the operator's log says which"

// status collects one reconcile's outcome before it is written.
type status struct {
	conditions []metav1.Condition
	// before are the conditions the round found.
	before     []metav1.Condition
	tools      []v1alpha1.ToolStatus
	overrides  []v1alpha1.ToolClassChange
	discovered bool
	uid        types.UID
	generation int64
	// mapRevision is the revision a map add-on serves, when it said.
	mapRevision string
	// toolsDigest is the round's tool-set digest, empty when not pinned.
	toolsDigest string
}

// maxExternal bounds a text another server wrote (an MCP server's error, a
// gateway's condition) before it goes into a condition.
const maxExternal = 512

// External is a text another server wrote, as a condition shows it: on one
// line, without control sequences, cut at maxExternal bytes.
func External(s string) string {
	s = kubeview.Line(s)
	if len(s) <= maxExternal {
		return s
	}
	cut := maxExternal
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func (s *status) set(condType string, ok bool, reason, message string) {
	st := metav1.ConditionFalse
	if ok {
		st = metav1.ConditionTrue
	}
	s.setStatus(condType, st, reason, message)
}

func (s *status) setStatus(condType string, st metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&s.conditions, metav1.Condition{Type: condType, Status: st, Reason: reason, Message: message, ObservedGeneration: s.generation})
}

func (s *status) get(condType string) (*metav1.Condition, bool) {
	c := meta.FindStatusCondition(s.conditions, condType)
	return c, c != nil && c.ObservedGeneration == s.generation
}

func (s *status) allTrue(kinds ...string) bool {
	for _, t := range kinds {
		if !meta.IsStatusConditionTrue(s.conditions, t) {
			return false
		}
	}
	return true
}

func (s *status) firstFalse(kinds ...string) string {
	for _, t := range kinds {
		if c := meta.FindStatusCondition(s.conditions, t); c != nil && c.Status != metav1.ConditionTrue {
			return fmt.Sprintf("%s: %s", t, c.Message)
		}
	}
	return ""
}

func (s *status) readyReason() string {
	if c := meta.FindStatusCondition(s.conditions, v1alpha1.ConditionReady); c != nil {
		return c.Reason
	}
	return ReasonNotReady
}

func (s *status) readyMessage() string {
	if c := meta.FindStatusCondition(s.conditions, v1alpha1.ConditionReady); c != nil {
		return c.Message
	}
	return ""
}

// SetupWithManager registers the controller: connectors (a changed spec, or
// a changed annotation: annotating a connector is how an operator asks for
// a discovery now without touching a field the chart owns), the backends it
// generates, the add-on Deployments and Secrets it reads, what the deny set
// of ADR 0037 is read from (the platform, every Deployment's Secrets, the
// Gateways), and CRDs by
// metadata only (their definitions are large; the probe needs their names).
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	inOperatorNS := predicate.NewPredicateFuncs(func(o client.Object) bool { return o.GetNamespace() == r.OperatorNamespace })
	backend := &unstructured.Unstructured{}
	backend.SetGroupVersionKind(backendGVK)
	toConnectorsOfAddon := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, o client.Object) []reconcile.Request {
		addon := strings.TrimPrefix(o.GetName(), addonNamePrefix)
		return r.connectorsMatching(ctx, func(c v1alpha1.TakeCareConnector) bool { return c.Spec.MCP.Addon == addon })
	})
	toConnectorsOfService := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, o client.Object) []reconcile.Request {
		addon := strings.TrimPrefix(o.GetLabels()[discoveryv1.LabelServiceName], addonNamePrefix)
		return r.connectorsMatching(ctx, func(c v1alpha1.TakeCareConnector) bool { return c.Spec.MCP.Addon == addon })
	})
	toClusterConnectors := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, _ client.Object) []reconcile.Request {
		return r.connectorsMatching(ctx, func(c v1alpha1.TakeCareConnector) bool {
			return c.Spec.Kubernetes != nil && (len(c.Spec.Kubernetes.ExtraResources) > 0 || c.Spec.Kubernetes.ReadNodePools)
		})
	})
	// The deny set of ADR 0037 is read from the platform, the Deployments
	// and the Gateways at every check: a change there is checked again at
	// once by the connectors that send a credential, not at the next
	// discovery.
	toCredentialConnectors := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, _ client.Object) []reconcile.Request {
		return r.connectorsMatching(ctx, func(c v1alpha1.TakeCareConnector) bool {
			return len(c.Spec.MCP.HeadersFrom) > 0 || (c.Spec.Cluster != nil && c.Spec.Cluster.AlertTokenSecretRef != nil)
		})
	})
	deploymentSecrets := predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			old, okOld := e.ObjectOld.(*appsv1.Deployment)
			updated, okNew := e.ObjectNew.(*appsv1.Deployment)
			return okOld && okNew && deploymentSecretsChanged(old, updated)
		},
	}
	gateway := &unstructured.Unstructured{}
	gateway.SetGroupVersionKind(gatewayGVK)
	return ctrl.NewControllerManagedBy(mgr).
		Named("connector").
		For(&v1alpha1.TakeCareConnector{}, builder.WithPredicates(predicate.Or[client.Object](predicate.GenerationChangedPredicate{}, predicate.AnnotationChangedPredicate{}))).
		Owns(backend).
		Watches(&appsv1.Deployment{}, toConnectorsOfAddon, builder.WithPredicates(inOperatorNS, predicate.NewPredicateFuncs(func(o client.Object) bool {
			return strings.HasPrefix(o.GetName(), addonNamePrefix)
		}))).
		Watches(&appsv1.Deployment{}, toCredentialConnectors, builder.WithPredicates(inOperatorNS, deploymentSecrets)).
		Watches(&v1alpha1.TakeCarePlatform{}, toCredentialConnectors, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(gateway, toCredentialConnectors, builder.WithPredicates(inOperatorNS, predicate.GenerationChangedPredicate{})).
		// Endpoint readiness changes at once when a server's readiness does
		// (a revoked Slack token): seen now, not at the next discovery.
		Watches(&discoveryv1.EndpointSlice{}, toConnectorsOfService, builder.WithPredicates(inOperatorNS, predicate.NewPredicateFuncs(func(o client.Object) bool {
			return strings.HasPrefix(o.GetLabels()[discoveryv1.LabelServiceName], addonNamePrefix)
		}))).
		WatchesMetadata(&apiextensionsv1.CustomResourceDefinition{}, toClusterConnectors).
		Complete(r)
}

func (r *Reconciler) connectorsMatching(ctx context.Context, match func(v1alpha1.TakeCareConnector) bool) []reconcile.Request {
	var list v1alpha1.TakeCareConnectorList
	if err := r.List(ctx, &list, client.InNamespace(r.OperatorNamespace)); err != nil {
		return nil
	}
	var out []reconcile.Request
	for _, c := range list.Items {
		if match(c) {
			out = append(out, reconcile.Request{Namespace: c.Namespace, Name: c.Name})
		}
	}
	slices.SortFunc(out, func(a, b reconcile.Request) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// ResolveDestination returns the target of a destination declared on a
// report connector: the operator checks the destination on its side before
// calling the server, which checks it again (spec 05).
func ResolveDestination(c *v1alpha1.TakeCareConnector, name string) (string, error) {
	if c.Spec.Report == nil {
		return "", fmt.Errorf("connector %s is not a report connector", c.Name)
	}
	for _, d := range c.Spec.Report.Destinations {
		if d.Name == name {
			return d.Target, nil
		}
	}
	return "", fmt.Errorf("connector %s declares no destination %q", c.Name, name)
}

// ReportEndpoint is where the operator calls a report connector's tool (spec
// 05): an add-on's Service in the connector's namespace, or the declared
// URL with its headers from Secrets. It never checks readiness: a call that
// fails says why.
func ReportEndpoint(ctx context.Context, c client.Reader, conn *v1alpha1.TakeCareConnector) (mcp.Endpoint, error) {
	return callEndpoint(ctx, c, conn, v1alpha1.ConnectorReport)
}

// MapEndpoint is where the operator calls a map connector's entry tool, like
// ReportEndpoint: the add-on's Service, or the declared URL with its
// headers. ReadTools are its tools of class read.
func MapEndpoint(ctx context.Context, c client.Reader, conn *v1alpha1.TakeCareConnector) (mcp.Endpoint, error) {
	ep, err := callEndpoint(ctx, c, conn, v1alpha1.ConnectorMap)
	ep.ReadTools = map[string]bool{}
	for _, t := range conn.Status.Tools {
		ep.ReadTools[t.Name] = t.Class == v1alpha1.ToolRead
	}
	return ep, err
}

// PisteurEndpoint is where the Pisteur's collector reads a cluster
// connector (spec 17 §5.3), like ReportEndpoint: the add-on's Service, or
// the declared URL with its headers. StateTools are its tools classed read
// and not content; Namespaces are the ones it may name.
func PisteurEndpoint(ctx context.Context, c client.Reader, conn *v1alpha1.TakeCareConnector, namespaces []string) (mcp.Endpoint, error) {
	ep, err := callEndpoint(ctx, c, conn, v1alpha1.ConnectorCluster)
	ep.Pisteur, ep.Namespaces, ep.StateTools = true, namespaces, map[string]bool{}
	for _, t := range conn.Status.Tools {
		ep.StateTools[t.Name] = t.Class == v1alpha1.ToolRead && !t.Content
	}
	return ep, err
}

func callEndpoint(ctx context.Context, c client.Reader, conn *v1alpha1.TakeCareConnector, t v1alpha1.ConnectorType) (mcp.Endpoint, error) {
	ep := mcp.Endpoint{Types: conn.Spec.Types, Addon: conn.Spec.MCP.Addon != ""}
	if !slices.Contains(conn.Spec.Types, t) {
		return ep, fmt.Errorf("connector %s is not a %s connector", conn.Name, t)
	}
	if conn.Spec.MCP.Addon != "" {
		ep.URL = AddonURL(conn.Spec.MCP.Addon, conn.Namespace, addonPath)
		return ep, nil
	}
	at, ok := parseAddress(conn.Spec.MCP.URL)
	if !ok {
		return ep, fmt.Errorf("connector %s: %s", conn.Name, addressNotValid)
	}
	ep.URL = at.url()
	headers, _, problem, err := headerValues(ctx, c, conn)
	if err != nil {
		return ep, fmt.Errorf("connector %s: %w", conn.Name, err)
	}
	if problem != "" {
		return ep, fmt.Errorf("connector %s: %s", conn.Name, problem)
	}
	ep.Headers = headers
	return ep, nil
}
