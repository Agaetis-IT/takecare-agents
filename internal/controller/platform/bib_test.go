// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package platform

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// BibReady (ADR 0030, decision 4): IssuerUnknown until the cluster's issuer
// and keys are first read, Ready once they are, DiscoveryUnreadable when a
// later read fails, the keys kept; never the platform's Ready.
func TestBibReady(t *testing.T) {
	t.Parallel()
	var serving atomic.Bool
	issuer := "https://kubernetes.default.svc.cluster.local"
	keys := &bib.Reader{Interval: time.Hour, Fetch: func(_ context.Context, path string) ([]byte, error) {
		if !serving.Load() {
			return nil, errors.New("HTTP 503")
		}
		if path == bib.DiscoveryPath {
			return []byte(`{"issuer":"` + issuer + `","jwks_uri":"` + issuer + `/openid/v1/jwks"}`), nil
		}
		return []byte(`{"keys":[{"kty":"RSA","n":"a","e":"AQAB"}]}`), nil
	}}
	events := keys.Subscribe()
	h := startWith(t, func(r *Reconciler) { r.Bib, r.BibEvents = keys, events })
	h.gateway()
	h.secret(engineNS, DummyKeySecretName, DummyKeyField, "dummy")
	h.secret(operatorNS, providerSecret, apiKeyField, "key-in-test")
	h.platform(model(defaultModel, providerSecret))
	backend := &unstructured.Unstructured{}
	backend.SetGroupVersionKind(backendGVKTest)
	h.eventually("the model's backend exists", func() bool {
		return h.c.Get(h.ctx, client.ObjectKey{Namespace: operatorNS, Name: "model-" + defaultModel}, backend) == nil
	})
	h.must(testenv.UpdateStatus(h.ctx, h.c, backend, func(obj *unstructured.Unstructured) {
		obj.Object["status"] = map[string]any{keyConds: []any{trueCondition(condAccepted)}}
	}))

	keys.Read(h.ctx)
	h.waitCondition(v1alpha1.ConditionBibReady, metav1.ConditionFalse, v1alpha1.ReasonIssuerUnknown)
	h.waitCondition(v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)

	serving.Store(true)
	keys.Read(h.ctx)
	if c := h.waitCondition(v1alpha1.ConditionBibReady, metav1.ConditionTrue, v1alpha1.ReasonBibReady); !strings.Contains(c.Message, issuer) {
		t.Errorf("BibReady message %q does not name the issuer", c.Message)
	}

	serving.Store(false)
	keys.Read(h.ctx)
	c := h.waitCondition(v1alpha1.ConditionBibReady, metav1.ConditionFalse, v1alpha1.ReasonDiscoveryUnreadable)
	if !strings.Contains(c.Message, "kept") || strings.Contains(c.Message, `"keys"`) {
		t.Errorf("DiscoveryUnreadable message %q: want the kept keys named, never the document", c.Message)
	}
	if got := keys.Keys(); got.Issuer != issuer || got.JWKS == "" {
		t.Errorf("keys after a failed read = %+v, want the last good ones", got)
	}
	h.waitCondition(v1alpha1.ConditionReady, metav1.ConditionTrue, ReasonReady)
}
