// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	credNS      = "takecare-system"
	connTickets = "tickets"
	eastAlerts  = "east-alerts"
	ticketsKey  = "tickets-token"
	ropeTLS     = "the TLS material of the Gateway takecare-rope"
)

func fakeReader(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
}

// secret is an Opaque Secret of the operator namespace with one key,
// bound to the connector named by bound ("": no label).
func secret(name, bound, value string) *corev1.Secret {
	s := &corev1.Secret{Name: name, Namespace: credNS, Data: map[string][]byte{tokenKey: []byte(value)}}
	if bound != "" {
		s.Labels = map[string]string{v1alpha1.LabelConnectorCredential: bound}
	}
	return s
}

func urlConnector(name, secretName string) *v1alpha1.TakeCareConnector {
	return &v1alpha1.TakeCareConnector{
		Name: name, Namespace: credNS,
		Spec: v1alpha1.TakeCareConnectorSpec{
			Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorTickets},
			MCP: v1alpha1.MCPSpec{URL: urlHTTPS, HeadersFrom: []v1alpha1.HeaderFrom{
				{Name: headerAuth, SecretKeyRef: v1alpha1.SecretKeyRef{Name: secretName, Key: tokenKey}},
			}},
		},
	}
}

// ADR 0037: a header's Secret is sent only when bound to its connector by
// the label, and never when it is one of the platform's own Secrets, even
// with the label.
func TestHeaderValues(t *testing.T) {
	platformObjs := []client.Object{
		&v1alpha1.TakeCarePlatform{
			Name: "main",
			Spec: v1alpha1.TakeCarePlatformSpec{Models: []v1alpha1.ModelSpec{{
				Name: "default", BaseURL: "https://llm.example.com/v1", Model: "m",
				APIKeySecretRef: v1alpha1.SecretKeyRef{Name: "provider-key", Key: tokenKey},
			}}},
		},
		&appsv1.Deployment{
			Name: "takecare-addon-report-slack", Namespace: credNS,
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "server", Env: []corev1.EnvVar{{Name: "SLACK_TOKEN", ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{Name: "slack-bot", Key: tokenKey},
				}}}}},
			}}},
		},
		&appsv1.Deployment{
			Name: "takecare-operator", Namespace: credNS,
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "operator", Args: []string{"--" + FlagAlertsTokenSecret + "=my-intake"}}},
				Volumes:    []corev1.Volume{{Name: "ca", Secret: &corev1.SecretVolumeSource{SecretName: corpCA}}},
			}}},
		},
		&v1alpha1.TakeCareConnector{
			Name: eastName, Namespace: credNS,
			Spec: v1alpha1.TakeCareConnectorSpec{
				Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster},
				MCP:   v1alpha1.MCPSpec{URL: "https://east.example.com/mcp"},
				Cluster: &v1alpha1.ClusterSpec{Name: eastName, AlertTokenSecretRef: &v1alpha1.SecretRef{Name: eastAlerts}, TLS: v1alpha1.ClusterTLS{
					CASecretRef: v1alpha1.SecretRef{Name: "east-ca"}, ClientCertSecretRef: v1alpha1.SecretRef{Name: "east-client"},
				}},
			},
		},
		// What the chart renders for the Rope: a listener's certificate,
		// read by the gateway's controller, mounted by no Deployment.
		&unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "gateway.networking.k8s.io/v1", keyKind: gatewayGVK.Kind,
			"metadata": map[string]any{keyName: "takecare-rope", keyNamespace: credNS},
			"spec": map[string]any{
				"listeners": []any{
					map[string]any{keyName: "https", "tls": map[string]any{"certificateRefs": []any{
						map[string]any{keyName: "rope-tls"},
						map[string]any{keyKind: kindSecret, keyName: "rope-tls-2", keyNamespace: credNS},
						// Another namespace's, another kind: not a Secret of
						// this namespace.
						map[string]any{keyName: "elsewhere-tls", keyNamespace: "other"},
						map[string]any{"group": "example.com", keyKind: "Certificate", keyName: "custom-tls"},
					}}},
					map[string]any{keyName: "http"},
				},
				"tls": map[string]any{"backend": map[string]any{"clientCertificateRef": map[string]any{keyName: "gateway-client"}}},
			},
		}},
	}
	tests := []struct {
		name, secret, bound string
		typ                 corev1.SecretType
		url                 string
		reason, want        string
	}{
		{name: "bound to the connector", secret: ticketsKey, bound: connTickets},
		{name: "bound, explicitly Opaque", secret: ticketsKey, bound: connTickets, typ: corev1.SecretTypeOpaque},
		{"not bound", ticketsKey, "", "", "", ReasonSecretNotAllowed, "is not bound to a connector"},
		{"bound to another connector", ticketsKey, "crm", "", "", ReasonSecretNotAllowed, "is bound to the connector crm"},
		{"missing", "", "", "", "", ReasonSecretMissing, "does not exist"},
		{"the intake's default token, with the label", DefaultAlertsTokenSecret, connTickets, "", "", ReasonSecretNotAllowed, whatIntakeToken},
		{"the intake's token named by the operator's flag, with the label", "my-intake", connTickets, "", "", ReasonSecretNotAllowed, whatIntakeToken},
		{"a provider key, with the label", "provider-key", connTickets, "", "", ReasonSecretNotAllowed, "the provider key of model default"},
		{"an add-on's token, with the label", "slack-bot", connTickets, "", "", ReasonSecretNotAllowed, "the Deployment takecare-addon-report-slack uses"},
		{"a mounted CA bundle, with the label", corpCA, connTickets, "", "", ReasonSecretNotAllowed, "the Deployment takecare-operator uses"},
		{"a cluster's TLS material, with the label", "east-client", connTickets, "", "", ReasonSecretNotAllowed, "the TLS material of connector east"},
		{"a cluster's alert token, with the label", eastAlerts, connTickets, "", "", ReasonSecretNotAllowed, "the alert token of connector east"},
		{"a Gateway listener's certificate, with the label", "rope-tls", connTickets, "", "", ReasonSecretNotAllowed, ropeTLS},
		{"a Gateway listener's certificate named with its kind and namespace", "rope-tls-2", connTickets, "", "", ReasonSecretNotAllowed, ropeTLS},
		{"a Gateway's backend client certificate, with the label", "gateway-client", connTickets, "", "", ReasonSecretNotAllowed, ropeTLS},
		{name: "a name a Gateway uses in another namespace", secret: "elsewhere-tls", bound: connTickets},
		{name: "a name a Gateway uses for another kind", secret: "custom-tls", bound: connTickets},
		{"a TLS Secret, with the label", ticketsKey, connTickets, corev1.SecretTypeTLS, "", ReasonSecretNotAllowed, "of type kubernetes.io/tls"},
		{"a service account token, with the label", ticketsKey, connTickets, corev1.SecretTypeServiceAccountToken, "", ReasonSecretNotAllowed, "of type kubernetes.io/service-account-token"},
		{"a Helm release, with the label", ticketsKey, connTickets, "helm.sh/release.v1", "", ReasonSecretNotAllowed, "of type helm.sh/release.v1"},
		{"registry credentials, with the label", ticketsKey, connTickets, corev1.SecretTypeDockerConfigJson, "", ReasonSecretNotAllowed, "of type kubernetes.io/dockerconfigjson"},
		// A connector stored before the API required https with headers.
		{"bound, over plain http", ticketsKey, connTickets, "", "http://" + urlHost + "/mcp", ReasonSecretNotAllowed, "needs an https:// url"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			name := tc.secret
			objs := append([]client.Object{}, platformObjs...)
			if name == "" {
				name = "absent"
			} else {
				s := secret(name, tc.bound, "value-"+name)
				s.Type = tc.typ
				objs = append(objs, s)
			}
			conn := urlConnector(connTickets, name)
			if tc.url != "" {
				conn.Spec.MCP.URL = tc.url
			}
			headers, reason, problem, err := headerValues(context.Background(), fakeReader(t, objs...), conn)
			if err != nil {
				t.Fatal(err)
			}
			if reason != tc.reason || !strings.Contains(problem, tc.want) {
				t.Fatalf("reason %q, problem %q; want %q containing %q", reason, problem, tc.reason, tc.want)
			}
			switch {
			case tc.reason == "" && headers.Get(headerAuth) != "value-"+name:
				t.Errorf("header = %q", headers.Get(headerAuth))
			case tc.reason != "" && headers != nil:
				t.Errorf("a refused Secret gave headers: %v", headers)
			}
		})
	}
}

func clusterWithToken(name, tokenSecret string, created time.Time) *v1alpha1.TakeCareConnector {
	return &v1alpha1.TakeCareConnector{
		Name: name, Namespace: credNS, CreationTimestamp: metav1.NewTime(created),
		Spec: v1alpha1.TakeCareConnectorSpec{
			Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorCluster},
			MCP:   v1alpha1.MCPSpec{URL: "https://" + name + ".example.com/mcp"},
			Cluster: &v1alpha1.ClusterSpec{Name: name, AlertTokenSecretRef: &v1alpha1.SecretRef{Name: tokenSecret}, TLS: v1alpha1.ClusterTLS{
				CASecretRef: v1alpha1.SecretRef{Name: name + "-ca"}, ClientCertSecretRef: v1alpha1.SecretRef{Name: name + "-client"},
			}},
		},
	}
}

// ADR 0037: a cluster connector's alert token is never a platform Secret,
// and a value already held stays with the intake or the older connector.
func TestAlertTokens(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	objs := []client.Object{
		secret(DefaultAlertsTokenSecret, "", "intake"),
		secret(eastAlerts, "", eastName),
		secret("west-alerts", "", eastName),  // the same value as east's, newer
		secret("north-alerts", "", "intake"), // the intake's value
		clusterWithToken("west", "west-alerts", t0.Add(time.Hour)),
		clusterWithToken(eastName, eastAlerts, t0),
		clusterWithToken("north", "north-alerts", t0),
		clusterWithToken("south", DefaultAlertsTokenSecret, t0),
		clusterWithToken("ring", "east-client", t0), // another connector's TLS material
		clusterWithToken("gone", "gone-alerts", t0), // no Secret: no token, not refused
		// Another connector's header credential: named in its headersFrom,
		// or carrying a connector's label.
		urlConnector(connTickets, ticketsKey),
		secret(ticketsKey, "", "header-named"),
		secret("crm-token", "crm", "header-bound"),
		clusterWithToken("named", ticketsKey, t0),
		clusterWithToken("tagged", "crm-token", t0),
	}
	own, tokens, err := AlertTokens(context.Background(), fakeReader(t, objs...), credNS, "")
	if err != nil {
		t.Fatal(err)
	}
	if string(own) != "intake" {
		t.Errorf("own token = %q", own)
	}
	want := map[string]string{
		eastName: "",
		"gone":   "",
		"west":   "the same as connector east's",
		"north":  "the same as the alert intake's own token",
		"south":  whatIntakeToken,
		"ring":   "the TLS material of connector east",
		"named":  "a header credential of connector tickets",
		"tagged": "a header credential bound to connector crm",
	}
	if len(tokens) != len(want) {
		t.Fatalf("%d tokens, want %d: %+v", len(tokens), len(want), tokens)
	}
	for _, tok := range tokens {
		w := want[tok.Connector]
		switch {
		case w == "" && tok.Refused != "":
			t.Errorf("%s refused: %s", tok.Connector, tok.Refused)
		case w != "" && !strings.Contains(tok.Refused, w):
			t.Errorf("%s: refused %q, want %q", tok.Connector, tok.Refused, w)
		case w != "" && tok.Token != nil:
			t.Errorf("%s: a refused token is kept", tok.Connector)
		}
	}
	if tokens[0].Connector != eastName {
		t.Errorf("not in age order: %s first", tokens[0].Connector)
	}
}

// A name no Secret can have refuses its own connector's token and says so;
// the others keep theirs. The refused connector holds no value: a newer one
// with the value it had is taken, as with a missing Secret, while the older
// one's status names the fault.
func TestAlertTokensNameNoSecretCanHave(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, name := range []string{"a/b", "..", "a%b", "East_Alerts", strings.Repeat("a", 254)} {
		c := fakeReader(t,
			secret(DefaultAlertsTokenSecret, "", "intake"),
			secret("west-alerts", "", "west"),
			secret("north-alerts", "", "west"),
			clusterWithToken(eastName, name, t0),
			clusterWithToken("west", "west-alerts", t0.Add(time.Hour)),
			clusterWithToken("north", "north-alerts", t0.Add(2*time.Hour)),
			urlConnector("crm", name), // the name is also one of the deny set's
		)
		own, tokens, err := AlertTokens(t.Context(), c, credNS, "")
		if err != nil || string(own) != "intake" || len(tokens) != 3 {
			t.Fatalf("%.20s: own %q, %+v, %v", name, own, tokens, err)
		}
		if east := tokens[0]; east.Connector != eastName || east.Token != nil || !strings.Contains(east.Refused, "alertTokenSecretRef holds no valid Secret name: ") || strings.Contains(east.Refused, name) {
			t.Errorf("%.20s: %+v", name, east)
		}
		if west := tokens[1]; west.Refused != "" || string(west.Token) != "west" {
			t.Errorf("%.20s: west %+v", name, west)
		}
		if north := tokens[2]; north.Token != nil || !strings.Contains(north.Refused, "the same as connector west's") {
			t.Errorf("%.20s: north %+v", name, north)
		}
	}
}

// A Secret's name may hold dots: its token is taken.
func TestAlertTokensDottedName(t *testing.T) {
	const dotted = "east.alerts"
	c := fakeReader(t, secret(dotted, "", eastName), clusterWithToken(eastName, dotted, time.Time{}))
	_, tokens, err := AlertTokens(t.Context(), c, credNS, "")
	if err != nil || len(tokens) != 1 || tokens[0].Refused != "" || string(tokens[0].Token) != eastName {
		t.Errorf("%+v, %v", tokens, err)
	}
}

// A header Secret's name that no Secret can have is not shown, even when
// another connector names it too: it may be the credential itself.
func TestHeaderSecretNameIsNotShown(t *testing.T) {
	const pasted = "Pasted_TOKEN"
	for name, others := range map[string][]client.Object{
		"alone":           nil,
		"in the deny set": {clusterWithToken(eastName, pasted, time.Time{})},
	} {
		_, reason, problem, err := headerValues(t.Context(), fakeReader(t, others...), urlConnector(connTickets, pasted))
		if err != nil || reason != ReasonSecretMissing || !strings.Contains(problem, "header "+headerAuth+": secretKeyRef holds no valid Secret name: ") || strings.Contains(problem, pasted) {
			t.Errorf("%s: %s, %q, %v", name, reason, problem, err)
		}
	}
}

// A read that may succeed later refuses nobody and gives no token at all:
// a newer connector with the unread value does not take it meanwhile.
func TestAlertTokensReadLater(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	secrets := corev1.Resource("secrets")
	for name, failure := range map[string]error{
		"timeout":     apierrors.NewTimeoutError("slow", 1),
		"unavailable": apierrors.NewServiceUnavailable("starting"),
		"forbidden":   apierrors.NewForbidden(secrets, eastAlerts, errors.New("no role")),
		"no type":     errors.New("connection refused"),
	} {
		t.Run(name, func(t *testing.T) {
			base := fakeReader(t,
				secret(eastAlerts, "", "shared"),
				secret("west-alerts", "", "shared"),
				clusterWithToken(eastName, eastAlerts, t0),
				clusterWithToken("west", "west-alerts", t0.Add(time.Hour)),
			).(client.WithWatch)
			c := interceptor.NewClient(base, interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if key.Name == eastAlerts {
					return failure
				}
				return c.Get(ctx, key, obj, opts...)
			}})
			if _, tokens, err := AlertTokens(t.Context(), c, credNS, ""); !errors.Is(err, failure) || tokens != nil {
				t.Errorf("tokens %+v, %v", tokens, err)
			}
		})
	}
}
