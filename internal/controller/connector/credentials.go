// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// Reasons a connector's Secret is refused (ADR 0037).
const (
	// ReasonSecretNotAllowed: a header's Secret is not bound to the
	// connector by its label, or is one of the platform's own Secrets.
	ReasonSecretNotAllowed = "SecretNotAllowed"
	// ReasonAlertTokenNotAllowed: a cluster connector's alert token is one
	// of the platform's own Secrets, or the same value as the intake's or
	// an older connector's.
	ReasonAlertTokenNotAllowed = "AlertTokenNotAllowed"
)

// DefaultAlertsTokenSecret is the alert intake's token Secret when the
// chart names none (alerting.existingSecret empty).
const DefaultAlertsTokenSecret = "takecare-alerting"

// alertsTokenKey is the key of the token in an alert token Secret.
const alertsTokenKey = "token"

// whatIntakeToken says what the intake's token Secret is, in a refusal.
const whatIntakeToken = "the alert intake's token"

// FlagAlertsTokenSecret is the operator's flag naming the intake's token
// Secret: read from the Deployments' arguments, it puts a Secret the
// operator reads without mounting it in the deny set.
const FlagAlertsTokenSecret = "alerts-token-secret"

// platformSecrets are the Secrets of the namespace that hold the
// platform's own credentials, by name, with what each one is. It is
// derived at every call, never kept: the intake's token (its default name
// and the one the operator's flag gives), the models' provider keys, every
// Secret a Deployment of the namespace mounts or reads (the add-ons'
// tokens, the gateway's, the operator's CA bundle), the TLS material its
// Gateways name (the Rope's), and every Secret a
// connector names other than as a header (a propose token, a cluster's
// TLS material, an alert token). With alertTokens false, the connectors'
// alert tokens are left out: the intake's age rule decides between them.
func platformSecrets(ctx context.Context, c client.Reader, ns string, alertTokens bool) (map[string]string, error) {
	out := map[string]string{DefaultAlertsTokenSecret: whatIntakeToken}
	var platforms v1alpha1.TakeCarePlatformList
	if err := c.List(ctx, &platforms); err != nil {
		return nil, fmt.Errorf("list TakeCarePlatforms: %w", err)
	}
	for _, pl := range platforms.Items {
		for _, m := range pl.Spec.Models {
			out[m.APIKeySecretRef.Name] = "the provider key of model " + m.Name
		}
	}
	var deployments appsv1.DeploymentList
	if err := c.List(ctx, &deployments, client.InNamespace(ns)); err != nil {
		return nil, fmt.Errorf("list Deployments in %s: %w", ns, err)
	}
	for _, d := range deployments.Items {
		for _, name := range podSecrets(&d.Spec.Template.Spec) {
			out[name] = "a Secret the Deployment " + d.Name + " uses"
		}
		for _, name := range flaggedIntakeSecrets(&d) {
			out[name] = whatIntakeToken
		}
	}
	if err := gatewaySecrets(ctx, c, ns, out); err != nil {
		return nil, err
	}
	var conns v1alpha1.TakeCareConnectorList
	if err := c.List(ctx, &conns, client.InNamespace(ns)); err != nil {
		return nil, fmt.Errorf("list connectors in %s: %w", ns, err)
	}
	for _, conn := range conns.Items {
		if conn.Spec.Propose != nil {
			out[conn.Spec.Propose.TokenSecretRef.Name] = "the propose token of connector " + conn.Name
		}
		if cl := conn.Spec.Cluster; cl != nil {
			out[cl.TLS.CASecretRef.Name] = "the TLS material of connector " + conn.Name
			out[cl.TLS.ClientCertSecretRef.Name] = "the TLS material of connector " + conn.Name
			if alertTokens && cl.AlertTokenSecretRef != nil {
				out[cl.AlertTokenSecretRef.Name] = "the alert token of connector " + conn.Name
			}
		}
	}
	return out, nil
}

// gatewayGVK is the Gateway API's Gateway, read as unstructured like the
// platform controller does (Gateway API v1.6.1, standard channel).
var gatewayGVK = schema.GroupVersionKind{Group: "gateway.networking.k8s.io", Version: "v1", Kind: "Gateway"}

// A Secret's kind, and the namespace's key, in a Gateway API or
// agentgateway reference.
const (
	kindSecret   = "Secret"
	keyNamespace = "namespace"
)

// gatewaySecrets adds the Secrets the Gateways of the namespace present
// or use in TLS (a listener's certificateRefs, the gateway's backend client
// certificate): the gateway's controller reads them by name, no Deployment
// mounts them (the Rope's TLS, for one). A reference to another namespace
// or to another kind is not a Secret of this namespace. Without the
// Gateway API installed there is none.
func gatewaySecrets(ctx context.Context, c client.Reader, ns string, out map[string]string) error {
	var gateways unstructured.UnstructuredList
	gateways.SetGroupVersionKind(gatewayGVK.GroupVersion().WithKind(gatewayGVK.Kind + "List"))
	if err := c.List(ctx, &gateways, client.InNamespace(ns)); err != nil {
		if meta.IsNoMatchError(err) {
			return nil
		}
		return fmt.Errorf("list Gateways in %s: %w", ns, err)
	}
	add := func(gw string, ref map[string]any) {
		group, _, _ := unstructured.NestedString(ref, "group")
		kind, _, _ := unstructured.NestedString(ref, keyKind)
		refNS, _, _ := unstructured.NestedString(ref, keyNamespace)
		name, _, _ := unstructured.NestedString(ref, keyName)
		if group == "" && (kind == "" || kind == kindSecret) && (refNS == "" || refNS == ns) && name != "" {
			out[name] = "the TLS material of the Gateway " + gw
		}
	}
	for _, gw := range gateways.Items {
		listeners, _, _ := unstructured.NestedSlice(gw.Object, "spec", "listeners")
		for _, l := range listeners {
			lm, _ := l.(map[string]any)
			refs, _, _ := unstructured.NestedSlice(lm, "tls", "certificateRefs")
			for _, ref := range refs {
				if m, ok := ref.(map[string]any); ok {
					add(gw.GetName(), m)
				}
			}
		}
		if ref, ok, _ := unstructured.NestedMap(gw.Object, "spec", "tls", "backend", "clientCertificateRef"); ok {
			add(gw.GetName(), ref)
		}
	}
	return nil
}

// flaggedIntakeSecrets are the intake token Secrets a Deployment's
// containers name with the operator's flag.
func flaggedIntakeSecrets(d *appsv1.Deployment) []string {
	var out []string
	for _, ctr := range d.Spec.Template.Spec.Containers {
		for _, arg := range ctr.Args {
			if name, ok := strings.CutPrefix(arg, "--"+FlagAlertsTokenSecret+"="); ok && name != "" {
				out = append(out, name)
			}
		}
	}
	return out
}

// deploymentSecretsChanged says whether an update changed what the deny
// set takes from a Deployment: only then do connectors check again.
func deploymentSecretsChanged(old, updated *appsv1.Deployment) bool {
	return !slices.Equal(podSecrets(&old.Spec.Template.Spec), podSecrets(&updated.Spec.Template.Spec)) ||
		!slices.Equal(flaggedIntakeSecrets(old), flaggedIntakeSecrets(updated))
}

// podSecrets are the Secrets a pod template mounts or reads.
func podSecrets(spec *corev1.PodSpec) []string {
	var out []string
	for _, v := range spec.Volumes {
		if v.Secret != nil {
			out = append(out, v.Secret.SecretName)
		}
		if v.Projected != nil {
			for _, s := range v.Projected.Sources {
				if s.Secret != nil {
					out = append(out, s.Secret.Name)
				}
			}
		}
	}
	for _, ref := range spec.ImagePullSecrets {
		out = append(out, ref.Name)
	}
	for _, containers := range [][]corev1.Container{spec.InitContainers, spec.Containers} {
		for _, ctr := range containers {
			for _, e := range ctr.Env {
				if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
					out = append(out, e.ValueFrom.SecretKeyRef.Name)
				}
			}
			for _, e := range ctr.EnvFrom {
				if e.SecretRef != nil {
					out = append(out, e.SecretRef.Name)
				}
			}
		}
	}
	return out
}

// secretNameProblem says what a Secret's name breaks, to follow the field that
// holds it, or "". It never quotes the name, which may be a credential pasted
// in its place, so it is asked before the name is printed. It is asked before
// the read too: the client refuses some of these names itself, with an error
// of no type, which nothing tells from a failed read; the API server answers
// the others with a plain "not found".
func secretNameProblem(name string) string {
	broken := validation.IsDNS1123Subdomain(name)
	if len(broken) == 0 {
		return ""
	}
	return " holds no valid Secret name: " + strings.Join(broken, "; ")
}

// headerValues reads a url connector's headers from their Secrets (ADR
// 0037): the url must be https, and each Secret must be bound to the
// connector by its label, be of type Opaque and not be one of the
// platform's own. A Secret or key that is missing, or one refused, is a
// problem to report with its reason, not an error; a refused Secret's data
// is never read into a header.
func headerValues(ctx context.Context, c client.Reader, conn *v1alpha1.TakeCareConnector) (http.Header, string, string, error) {
	if len(conn.Spec.MCP.HeadersFrom) == 0 {
		return nil, "", "", nil
	}
	// The API refuses it since ADR 0037; a connector stored before the rule
	// still holds it, and spec 01's gap names it.
	if !strings.HasPrefix(conn.Spec.MCP.URL, "https://") {
		return nil, ReasonSecretNotAllowed, "headersFrom needs an https:// url: a credential is never sent in clear text; give mcp.url an https:// address", nil
	}
	denied, err := platformSecrets(ctx, c, conn.Namespace, true)
	if err != nil {
		return nil, "", "", err
	}
	var headers http.Header
	for _, h := range conn.Spec.MCP.HeadersFrom {
		name := h.SecretKeyRef.Name
		if problem := secretNameProblem(name); problem != "" {
			return nil, ReasonSecretMissing, "header " + h.Name + ": secretKeyRef" + problem, nil
		}
		if what, ok := denied[name]; ok {
			return nil, ReasonSecretNotAllowed, fmt.Sprintf("header %s: Secret %s/%s is %s, never sent as a connector's header", h.Name, conn.Namespace, name, what), nil
		}
		var secret corev1.Secret
		if err := c.Get(ctx, client.ObjectKey{Namespace: conn.Namespace, Name: name}, &secret); err != nil {
			if apierrors.IsNotFound(err) {
				return nil, ReasonSecretMissing, fmt.Sprintf("header %s: Secret %s/%s does not exist", h.Name, conn.Namespace, name), nil
			}
			return nil, "", "", fmt.Errorf("get Secret %s: %w", name, err)
		}
		// TLS keys, service account tokens, Helm releases, registry
		// credentials: never a header, label or not.
		if secret.Type != "" && secret.Type != corev1.SecretTypeOpaque {
			return nil, ReasonSecretNotAllowed, fmt.Sprintf("header %s: Secret %s/%s is of type %s, never sent as a connector's header: only an Opaque Secret is", h.Name, conn.Namespace, name, secret.Type), nil
		}
		if got := secret.Labels[v1alpha1.LabelConnectorCredential]; got != conn.Name {
			bound := "is not bound to a connector"
			if got != "" {
				bound = "is bound to the connector " + got
			}
			return nil, ReasonSecretNotAllowed, fmt.Sprintf("header %s: Secret %s/%s %s: label it %s=%s to send it as this connector's header", h.Name, conn.Namespace, name, bound, v1alpha1.LabelConnectorCredential, conn.Name), nil
		}
		value, ok := secret.Data[h.SecretKeyRef.Key]
		if !ok {
			return nil, ReasonSecretMissing, fmt.Sprintf("header %s: Secret %s/%s has no key %s", h.Name, conn.Namespace, name, h.SecretKeyRef.Key), nil
		}
		if headers == nil {
			headers = http.Header{}
		}
		headers.Set(h.Name, string(value))
	}
	return headers, "", "", nil
}

// AlertToken is a cluster connector's alert token as the intake takes it.
type AlertToken struct {
	Connector string
	Cluster   string
	// Token is empty when the Secret or its key is missing: a token
	// nobody can present.
	Token []byte
	// Refused says why the token is not taken, or "".
	Refused string
}

// AlertTokens reads the intake's own token and every cluster connector's
// (ADR 0016 §5, ADR 0037). A connector's token is refused when its Secret
// is one of the platform's own or a connector's header credential (named
// in headersFrom, or carrying a connector's label), or when its value is the
// intake's or an
// older connector's (by creation time, then name): the first one keeps
// it, so a newer connector never takes an existing cluster's alerts away.
// A name no Secret can have is that connector's own fault, which no retry
// repairs: its token alone is refused. It then holds no value, as with a
// missing Secret, and says so in its status. Any other failed read (a
// timeout, an unavailable API server, a missing right) fails the whole call,
// to be tried again: going on without a value that may exist would give it
// to a newer connector.
// intakeSecret names the intake's token Secret; empty:
// DefaultAlertsTokenSecret.
func AlertTokens(ctx context.Context, c client.Reader, ns, intakeSecret string) ([]byte, []AlertToken, error) {
	intakeSecret = cmp.Or(intakeSecret, DefaultAlertsTokenSecret)
	var intake corev1.Secret
	// A missing intake Secret is a token nobody can present.
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: intakeSecret}, &intake); client.IgnoreNotFound(err) != nil {
		return nil, nil, fmt.Errorf("token Secret: %w", err)
	}
	own := intake.Data[alertsTokenKey]
	denied, err := platformSecrets(ctx, c, ns, false)
	if err != nil {
		return nil, nil, err
	}
	denied[intakeSecret] = whatIntakeToken
	var conns v1alpha1.TakeCareConnectorList
	if err := c.List(ctx, &conns, client.InNamespace(ns)); err != nil {
		return nil, nil, fmt.Errorf("list connectors: %w", err)
	}
	// A header's value goes to the connector's server: it never also
	// identifies a cluster at the intake.
	for _, conn := range conns.Items {
		for _, h := range conn.Spec.MCP.HeadersFrom {
			denied[h.SecretKeyRef.Name] = "a header credential of connector " + conn.Name
		}
	}
	items := slices.DeleteFunc(conns.Items, func(c v1alpha1.TakeCareConnector) bool {
		return c.Spec.Cluster == nil || c.Spec.Cluster.AlertTokenSecretRef == nil
	})
	slices.SortFunc(items, func(a, b v1alpha1.TakeCareConnector) int {
		if t := a.CreationTimestamp.Compare(b.CreationTimestamp.Time); t != 0 {
			return t
		}
		return cmp.Compare(a.Name, b.Name)
	})
	type held struct {
		from  string
		token []byte
	}
	seen := []held{{from: "the alert intake's own token", token: own}}
	out := make([]AlertToken, 0, len(items))
	for _, conn := range items {
		t := AlertToken{Connector: conn.Name, Cluster: conn.Spec.Cluster.Name}
		name := conn.Spec.Cluster.AlertTokenSecretRef.Name
		if problem := secretNameProblem(name); problem != "" {
			t.Refused = "alertTokenSecretRef" + problem + ": the cluster has no alert token until it names an existing Secret"
			out = append(out, t)
			continue
		}
		if what, ok := denied[name]; ok {
			t.Refused = fmt.Sprintf("alertTokenSecretRef names %s, %s: give the cluster a token of its own", name, what)
			out = append(out, t)
			continue
		}
		var s corev1.Secret
		if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &s); err != nil {
			if !apierrors.IsNotFound(err) {
				return nil, nil, fmt.Errorf("get Secret %s: %w", name, err)
			}
			out = append(out, t)
			continue
		}
		if bound := s.Labels[v1alpha1.LabelConnectorCredential]; bound != "" {
			t.Refused = fmt.Sprintf("alertTokenSecretRef names %s, a header credential bound to connector %s: give the cluster a token of its own", name, bound)
			out = append(out, t)
			continue
		}
		t.Token = s.Data[alertsTokenKey]
		if len(t.Token) > 0 {
			if i := slices.IndexFunc(seen, func(h held) bool { return bytes.Equal(h.token, t.Token) }); i >= 0 {
				t.Refused = fmt.Sprintf("the token in %s is the same as %s, which came first: give the cluster a token of its own", name, seen[i].from)
				t.Token = nil
			} else {
				seen = append(seen, held{from: "connector " + conn.Name + "'s", token: t.Token})
			}
		}
		out = append(out, t)
	}
	return own, out, nil
}
