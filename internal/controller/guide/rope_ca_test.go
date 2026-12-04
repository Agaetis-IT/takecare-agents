// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"
	"unicode"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

const (
	issuerCA    = "corp-idp-ca"
	ropeBackend = ropePolicy + "-corp-idp"
)

// privateList is the fixture's list with its issuer behind a private CA.
func privateList() *v1alpha1.TakeCareApprovedList {
	l := approved(listed(shopBot, v1alpha1.CallerAssistant), listed(alice, v1alpha1.CallerPerson))
	l.Spec.Issuers[0].JWKSURL = "https://idp.takecare-system.svc:8443/realms/teams/certs"
	l.Spec.Issuers[0].CAConfigMap = issuerCA
	return l
}

// testCA is a self-signed CA certificate in PEM, made at run time.
func testCA(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "corp-idp test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func caConfigMap(data map[string]string) *corev1.ConfigMap {
	return &corev1.ConfigMap{Namespace: ns, Name: issuerCA, Data: data}
}

func (f *fixture) setList(t *testing.T, mutate func(*v1alpha1.TakeCareApprovedList)) {
	t.Helper()
	var l v1alpha1.TakeCareApprovedList
	if err := f.c.Get(context.Background(), client.ObjectKey{Name: bib.ListName}, &l); err != nil {
		t.Fatal(err)
	}
	mutate(&l)
	if err := f.c.Update(context.Background(), &l); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) backendExists(t *testing.T) bool {
	t.Helper()
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(bib.BackendGVK)
	err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: ropeBackend}, u)
	if client.IgnoreNotFound(err) != nil {
		t.Fatal(err)
	}
	return err == nil
}

// An issuer behind a private CA: its backend is rendered beside the
// policy, controlled by the Guide and labeled with it, and the policy
// fetches the keys through it, never by URL.
func TestRopePrivateCAIssuer(t *testing.T) {
	f := start(t, guideFixture(), caConfigMap(map[string]string{bib.CAKey: testCA(t)}))
	f.setList(t, func(l *v1alpha1.TakeCareApprovedList) { l.Spec = privateList().Spec })
	f.reconcile(t)
	b := f.get(t, bib.BackendGVK, ropeBackend)
	if ctl := metav1.GetControllerOfNoCopy(b); ctl == nil || ctl.Kind != v1alpha1.KindTakeCareGuide || ctl.Name != guideName {
		t.Errorf("the backend is controlled by %v", ctl)
	}
	if b.GetLabels()[RopeLabel] != guideName {
		t.Errorf("the backend's labels %v", b.GetLabels())
	}
	refs, _, _ := unstructured.NestedSlice(b.Object, "spec", "policies", "tls", "caCertificateRefs")
	if len(refs) != 1 || refs[0].(map[string]any)[fieldName] != issuerCA {
		t.Errorf("the backend's CA %v", refs)
	}
	providers, _, _ := unstructured.NestedSlice(f.get(t, bib.PolicyGVK, ropePolicy).Object, "spec", "traffic", "jwtAuthentication", "providers")
	remote, _, _ := unstructured.NestedMap(providers[0].(map[string]any), "jwks", "remote")
	if ref, _ := remote["backendRef"].(map[string]any); ref[fieldName] != ropeBackend || remote["url"] != nil {
		t.Errorf("the provider's jwks.remote %v", remote)
	}
	f.accept(t, metav1.ConditionTrue)
	if c := cond(f.reconcile(t), v1alpha1.ConditionRopeReady); c.Status != metav1.ConditionTrue {
		t.Errorf("RopeReady with the CA there: %+v", c)
	}

	// The issuer back on the system's roots: the backend goes, the URL is back.
	f.setList(t, func(l *v1alpha1.TakeCareApprovedList) { l.Spec = approved(l.Spec.Callers...).Spec })
	f.reconcile(t)
	if f.backendExists(t) {
		t.Error("the backend is left once the issuer has no CA")
	}
	providers, _, _ = unstructured.NestedSlice(f.get(t, bib.PolicyGVK, ropePolicy).Object, "spec", "traffic", "jwtAuthentication", "providers")
	if remote, _, _ := unstructured.NestedMap(providers[0].(map[string]any), "jwks", "remote"); remote["url"] != issuerURL+"/certs" || remote["backendRef"] != nil {
		t.Errorf("the provider's jwks.remote without a CA %v", remote)
	}
}

// A missing CA ConfigMap, or one without its key, is reported in RopeReady
// and read again; the policy and the backend stay rendered, refusing the
// issuer's tokens until the CA is there.
func TestRopeReportsAMissingCA(t *testing.T) {
	for _, tt := range []struct {
		name string
		objs []client.Object
		want string
	}{
		{"no ConfigMap", nil, "corp-idp (ConfigMap corp-idp-ca not found)"},
		{"no key", []client.Object{caConfigMap(map[string]string{"bundle.pem": "x"})}, "corp-idp (ConfigMap corp-idp-ca has no ca.crt)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := start(t, append([]client.Object{guideFixture()}, tt.objs...)...)
			f.setList(t, func(l *v1alpha1.TakeCareApprovedList) { l.Spec = privateList().Spec })
			f.reconcile(t)
			f.accept(t, metav1.ConditionTrue)
			g := f.reconcile(t)
			c := cond(g, v1alpha1.ConditionRopeReady)
			if c.Status != metav1.ConditionFalse || c.Reason != ReasonIssuerCAMissing || !strings.Contains(c.Message, tt.want) {
				t.Errorf("RopeReady: %+v", c)
			}
			if !f.backendExists(t) {
				t.Error("the backend is not rendered")
			}
		})
	}
}

// Without the Rope, the backends go with the route and the policy.
func TestRopeOffRemovesTheBackends(t *testing.T) {
	f := start(t, guideFixture(), caConfigMap(map[string]string{bib.CAKey: testCA(t)}))
	f.setList(t, func(l *v1alpha1.TakeCareApprovedList) { l.Spec = privateList().Spec })
	f.reconcile(t)
	if !f.backendExists(t) {
		t.Fatal("no backend rendered")
	}
	f.r.Rope = Rope{}
	f.reconcile(t)
	if f.backendExists(t) {
		t.Error("the backend is left without the Rope")
	}
}

// A CA bundle agentgateway cannot parse is reported as such and read
// again; the policy and the backend stay rendered.
func TestRopeReportsAnInvalidCA(t *testing.T) {
	for _, bundle := range []string{"not a certificate", "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"} {
		f := start(t, guideFixture(), caConfigMap(map[string]string{bib.CAKey: bundle}))
		f.setList(t, func(l *v1alpha1.TakeCareApprovedList) { l.Spec = privateList().Spec })
		f.reconcile(t)
		f.accept(t, metav1.ConditionTrue)
		g := f.reconcile(t)
		c := cond(g, v1alpha1.ConditionRopeReady)
		if c.Status != metav1.ConditionFalse || c.Reason != ReasonIssuerCAInvalid || !strings.Contains(c.Message, "corp-idp (ConfigMap corp-idp-ca: ca.crt is not PEM certificates)") {
			t.Errorf("RopeReady with %q: %+v", bundle, c)
		}
		if !f.backendExists(t) {
			t.Error("the backend is not rendered")
		}
	}
}

// partial marks the Bib policy Accepted True with agentgateway's reason
// PartiallyValid and the given message, as v1.7.0 does when it drops an
// issuer whose keys it cannot resolve.
func (f *fixture) partial(t *testing.T, message string) {
	t.Helper()
	f.accept(t, metav1.ConditionTrue)
	u := f.get(t, bib.PolicyGVK, ropePolicy)
	ancestors, _, _ := unstructured.NestedSlice(u.Object, fieldStatus, "ancestors")
	accepted := ancestors[0].(map[string]any)["conditions"].([]any)[0].(map[string]any)
	accepted["reason"], accepted["message"] = "PartiallyValid", message
	_ = unstructured.SetNestedSlice(u.Object, ancestors, fieldStatus, "ancestors")
	if err := f.c.Update(context.Background(), u); err != nil {
		t.Fatal(err)
	}
}

// A policy the gateway accepts only in part is not a ready Rope: an
// issuer's tokens are refused. RopeReady says so with the gateway's
// message, on one printable line and bounded, and the Guide is read again.
func TestRopePartiallyValidIsNotReady(t *testing.T) {
	f := start(t, guideFixture())
	f.reconcile(t)
	// agentgateway v1.7.0's words (plugins testdata trafficpolicy/
	// jwt-remote-url-missing-persisted-keyset.yaml), joined by errors.Join,
	// with a terminal escape, a bidirectional override and a long tail.
	keys := `jwks keyset for "https://idp.example.com/realms/teams/certs" isn't available (not yet fetched or fetch failed)`
	f.partial(t, keys+"\nsecond\x1b[31m error\u202e\t"+strings.Repeat("x", 2000))
	g := f.reconcile(t)
	c := cond(g, v1alpha1.ConditionRopeReady)
	if c.Status != metav1.ConditionFalse || c.Reason != ReasonPartiallyValid {
		t.Fatalf("RopeReady with a policy valid in part: %+v", c)
	}
	if !strings.Contains(c.Message, keys+" second[31m error xxx") {
		t.Errorf("the gateway's message is not carried on one line: %q", c.Message)
	}
	if strings.ContainsFunc(c.Message, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) {
		t.Errorf("the message keeps a control or format character: %q", c.Message)
	}
	if n := len([]rune(c.Message)); n > 1000 {
		t.Errorf("the message is not bounded: %d runes", n)
	}
	res, err := f.r.Reconcile(context.Background(), ctrl.Request{Namespace: ns, Name: guideName})
	if err != nil || res.RequeueAfter != requeueNotReady {
		t.Errorf("not read again: %+v, %v", res, err)
	}

	// Fully valid again: the Rope is ready.
	f.accept(t, metav1.ConditionTrue)
	if c := cond(f.reconcile(t), v1alpha1.ConditionRopeReady); c.Status != metav1.ConditionTrue {
		t.Errorf("RopeReady once the policy is valid: %+v", c)
	}
}

// resolve writes the gateway's ResolvedRefs on the Rope's route, next to
// its Accepted.
func (f *fixture) resolve(t *testing.T, status metav1.ConditionStatus, message string) {
	t.Helper()
	u := f.get(t, routes.HTTPRouteGVK, ropeRoute)
	parents, _, _ := unstructured.NestedSlice(u.Object, fieldStatus, "parents")
	p := parents[0].(map[string]any)
	p["conditions"] = append(p["conditions"].([]any), map[string]any{fieldType: "ResolvedRefs", fieldStatus: string(status),
		"reason": "BackendNotFound", "message": message, fieldObserved: u.GetGeneration()})
	_ = unstructured.SetNestedSlice(u.Object, parents, fieldStatus, "parents")
	if err := f.c.Update(context.Background(), u); err != nil {
		t.Fatal(err)
	}
}

// A route the gateway accepts but whose backend it cannot resolve (the
// operator's Rope Service missing or on another port) reaches nothing:
// RopeReady is False with BackendUnresolved and the gateway's words, on
// one printable line and bounded, and the Guide is read again.
func TestRopeBackendUnresolvedIsNotReady(t *testing.T) {
	f := start(t, guideFixture())
	f.reconcile(t)
	f.accept(t, metav1.ConditionTrue)
	f.resolve(t, metav1.ConditionFalse, "service takecare-system/takecare-operator-rope not found\n\x1b[31m"+strings.Repeat("x", 2000))
	g := f.reconcile(t)
	c := cond(g, v1alpha1.ConditionRopeReady)
	if c.Status != metav1.ConditionFalse || c.Reason != ReasonBackendUnresolved || !strings.Contains(c.Message, "takecare-operator-rope not found [31mxxx") {
		t.Fatalf("RopeReady with an unresolved backend: %+v", c)
	}
	if strings.ContainsFunc(c.Message, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) || len([]rune(c.Message)) > 1000 {
		t.Errorf("the message is not printable and bounded: %q", c.Message)
	}
	if cond(g, v1alpha1.ConditionReady).Status == metav1.ConditionTrue {
		t.Error("Ready with an unresolved backend")
	}
	res, err := f.r.Reconcile(context.Background(), ctrl.Request{Namespace: ns, Name: guideName})
	if err != nil || res.RequeueAfter != requeueNotReady {
		t.Errorf("not read again: %+v, %v", res, err)
	}
	f.accept(t, metav1.ConditionTrue)
	f.resolve(t, metav1.ConditionTrue, "")
	if c := cond(f.reconcile(t), v1alpha1.ConditionRopeReady); c.Status != metav1.ConditionTrue {
		t.Errorf("RopeReady once the backend resolves: %+v", c)
	}
}

// The prune deletes only the backends this Guide controls: one carrying
// the Guide's Rope label but controlled by another Guide, by another kind
// or by nothing stays.
func TestRopePruneKeepsBackendsItDoesNotControl(t *testing.T) {
	const uid = types.UID("guide-uid")
	g := guideFixture()
	g.UID = uid
	foreign := func(name string, ref *metav1.OwnerReference) client.Object {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(bib.BackendGVK)
		u.SetNamespace(ns)
		u.SetName(name)
		u.SetLabels(map[string]string{RopeLabel: guideName})
		if ref != nil {
			u.SetOwnerReferences([]metav1.OwnerReference{*ref})
		}
		return u
	}
	ctl := func(kind string, uid types.UID) *metav1.OwnerReference {
		return &metav1.OwnerReference{APIVersion: v1alpha1.GroupVersion.String(), Kind: kind, Name: guideName, UID: uid, Controller: new(true)}
	}
	kept := map[string]client.Object{
		ropePolicy + "-other-guide": foreign(ropePolicy+"-other-guide", ctl(v1alpha1.KindTakeCareGuide, "other-uid")),
		ropePolicy + "-other-kind":  foreign(ropePolicy+"-other-kind", ctl("TakeCareDoc", uid)),
		ropePolicy + "-no-owner":    foreign(ropePolicy+"-no-owner", nil),
	}
	objs := make([]client.Object, 0, 2+len(kept))
	objs = append(objs, g, caConfigMap(map[string]string{bib.CAKey: testCA(t)}))
	for _, o := range kept {
		objs = append(objs, o)
	}
	f := start(t, objs...)
	f.setList(t, func(l *v1alpha1.TakeCareApprovedList) { l.Spec = privateList().Spec })
	f.reconcile(t)
	if !f.backendExists(t) {
		t.Fatal("no backend rendered")
	}
	// The issuer back on the system's roots: the Guide's own backend goes.
	f.setList(t, func(l *v1alpha1.TakeCareApprovedList) { l.Spec = approved(l.Spec.Callers...).Spec })
	f.reconcile(t)
	if f.backendExists(t) {
		t.Error("the Guide's own backend is left")
	}
	for name := range kept {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(bib.BackendGVK)
		if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, u); err != nil {
			t.Errorf("backend %s: %v", name, err)
		}
	}
}
