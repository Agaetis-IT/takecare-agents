// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package rope

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/go-logr/logr/funcr"
	corev1 "k8s.io/api/core/v1"
	apiextensionsclient "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/wait"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

// Against a real API server: a record holds its caller's digest and its
// turn's, and the message sent again gets that turn. Then, with the CRD of
// an earlier release, which drops the field, a message is refused as an
// internal error that names the chart in the log only, and no record is
// left that its own caller could not read.
func TestDigestsStoredOrRefused(t *testing.T) {
	cfg := testenv.Start(t)
	s := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(s); err != nil {
			t.Fatal(err)
		}
	}
	c, err := client.New(cfg, client.Options{Scheme: s})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, c: c}
	if err := c.Create(t.Context(), &corev1.Namespace{Name: ns}); err != nil {
		t.Fatal(err)
	}
	h, ctx := restarted(f, c, c)
	// The operator's debug verbosity: past it, client-go writes whole bodies.
	var logs bytes.Buffer
	ctx = log.IntoContext(ctx, funcr.New(func(_, args string) { fmt.Fprintln(&logs, args) }, funcr.Options{Verbosity: 1}))

	res, err := h.SendMessage(ctx, send("first", "m-1"))
	if err != nil {
		t.Fatal(err)
	}
	name := res.(*a2a.Task).ContextID
	stored := f.record(name)
	if stored.Spec.CallerDigest != digestOf(aliceSubject) || len(stored.Status.Turns) != 1 || stored.Status.Turns[0].MessageDigest != Digest(personAlice, "m-1") {
		t.Errorf("stored %+v, turns %+v", stored.Spec, stored.Status.Turns)
	}
	f.end(name, v1alpha1.TurnAnswered, "one")
	for range 2 {
		if res, err = h.SendMessage(ctx, sendIn("second", "m-2", name, "")); err != nil || string(res.(*a2a.Task).ID) != TaskID(name, 2) {
			t.Fatalf("the second message: %+v, %v", res, err)
		}
	}
	if n := len(f.record(name).Status.Turns); n != 2 {
		t.Errorf("%d turns, want 2", n)
	}

	cs, err := apiextensionsclient.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	dropCallerDigest(t, cs, c)
	_, err = h.SendMessage(ctx, send("lost", "m-old"))
	if !errors.Is(err, a2a.ErrInternalError) || err.Error() != a2a.ErrInternalError.Error() {
		t.Errorf("with the older CRD: %v, want the bare internal error", err)
	}
	if n := len(f.conversations()); n != 1 {
		t.Errorf("%d records, want the first one only", n)
	}
	if out := logs.String(); !strings.Contains(out, "takecare-crds") || strings.Contains(out, digestOf(aliceSubject)) || strings.Contains(out, "lost") {
		t.Errorf("the log: %s", out)
	}
}

// dropCallerDigest puts the CRD as it was before the field, and waits for
// the API server to drop it.
func dropCallerDigest(t *testing.T, cs apiextensionsclient.Interface, c client.Client) {
	t.Helper()
	crds := cs.ApiextensionsV1().CustomResourceDefinitions()
	crd, err := crds.Get(t.Context(), "takecareconversations.takecare.agaetis.fr", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range crd.Spec.Versions {
		delete(crd.Spec.Versions[i].Schema.OpenAPIV3Schema.Properties["spec"].Properties, "callerDigest")
	}
	if _, err := crds.Update(t.Context(), crd, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	// A value the pattern refuses is taken once the field is unknown.
	probe := endedRecord()
	probe.Spec.CallerDigest = "not a digest"
	if err := wait.PollUntilContextTimeout(t.Context(), 50*time.Millisecond, 30*time.Second, true, func(ctx context.Context) (bool, error) {
		return c.Create(ctx, probe.DeepCopy(), client.DryRunAll) == nil, nil
	}); err != nil {
		t.Fatalf("the CRD without the field: %v", err)
	}
}
