// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package verdict

import (
	"context"
	"errors"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const (
	judged    = "judged"
	judgedUID = types.UID("judged-uid")
	absent    = v1alpha1.RunPhase("absent") // no such run
)

// run is the judged run of a kind in a phase, none when absent.
func run(t *testing.T, kind v1alpha1.VerdictTargetKind, phase v1alpha1.RunPhase) []client.Object {
	t.Helper()
	if phase == absent {
		return nil
	}
	st := v1alpha1.RunStatus{Phase: phase, TraceID: traceID}
	var o client.Object
	switch kind {
	case v1alpha1.VerdictOnInvestigation:
		x := &v1alpha1.TakeCareInvestigation{}
		x.Status.RunStatus, o = st, x
	case v1alpha1.VerdictOnReview:
		x := &v1alpha1.TakeCareReview{}
		x.Status.RunStatus, o = st, x
	case v1alpha1.VerdictOnMaintenance:
		x := &v1alpha1.TakeCareMaintenance{}
		x.Status.RunStatus, o = st, x
	case v1alpha1.VerdictOnPeakReview:
		x := &v1alpha1.TakeCarePeakReview{}
		x.Status.RunStatus, o = st, x
	default:
		t.Fatalf("no run of kind %s", kind)
	}
	o.SetName(judged)
	o.SetNamespace(ns)
	o.SetUID(judgedUID)
	return []client.Object{o}
}

// apiReader counts the reads made outside the cache, and fails them with
// err when it is set.
type apiReader struct {
	client.Reader
	reads int
	err   error
}

func (r *apiReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	r.reads++
	if r.err != nil {
		return r.err
	}
	return r.Reader.Get(ctx, key, obj, opts...)
}

// behind is a reconciler whose cache holds the run in one phase and whose
// API server holds it in another, with a verdict on that run.
func behind(t *testing.T, kind v1alpha1.VerdictTargetKind, cached, live v1alpha1.RunPhase) (*Reconciler, *apiReader, *v1alpha1.TakeCareVerdict) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	v := &v1alpha1.TakeCareVerdict{
		Name: "v", Namespace: ns,
		Spec: v1alpha1.TakeCareVerdictSpec{TargetRef: v1alpha1.VerdictTargetRef{Kind: kind, Name: judged}, Value: v1alpha1.VerdictWrong, Actor: actor},
	}
	cache := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(v).WithObjects(append(run(t, kind, cached), v)...).Build()
	api := &apiReader{Reader: fake.NewClientBuilder().WithScheme(scheme).WithObjects(run(t, kind, live)...).Build()}
	return &Reconciler{Client: cache, Reader: api}, api, v
}

// reconcile reconciles the verdict once and returns its Recorded condition.
func reconcile(t *testing.T, r *Reconciler, v *v1alpha1.TakeCareVerdict) (*metav1.Condition, error) {
	t.Helper()
	_, rerr := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(v)})
	if err := r.Get(context.Background(), client.ObjectKeyFromObject(v), v); err != nil {
		t.Fatal(err)
	}
	return meta.FindStatusCondition(v.Status.Conditions, v1alpha1.ConditionRecorded), rerr
}

// A refusal is final, so it is decided on the API server's copy of the run,
// never on a cached one that may be behind; a run the cache shows ended
// costs no other read.
func TestRefusalReadsTheRunAgain(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		cached, live v1alpha1.RunPhase
		reason       string
		reads        int
	}{
		"ended, the cache still running":  {v1alpha1.RunRunning, v1alpha1.RunCompleted, v1alpha1.ReasonRecorded, 1},
		"ended, the cache without it":     {absent, v1alpha1.RunFailed, v1alpha1.ReasonRecorded, 1},
		"ended in the cache":              {v1alpha1.RunCompleted, v1alpha1.RunCompleted, v1alpha1.ReasonRecorded, 0},
		"really running":                  {v1alpha1.RunRunning, v1alpha1.RunRunning, v1alpha1.ReasonTargetNotEnded, 1},
		"running, the cache without it":   {absent, v1alpha1.RunRunning, v1alpha1.ReasonTargetNotEnded, 1},
		"really absent":                   {absent, absent, v1alpha1.ReasonTargetNotFound, 1},
		"deleted, the cache still queued": {v1alpha1.RunQueued, absent, v1alpha1.ReasonTargetNotFound, 1},
	} {
		for _, kind := range []v1alpha1.VerdictTargetKind{
			v1alpha1.VerdictOnInvestigation, v1alpha1.VerdictOnReview, v1alpha1.VerdictOnMaintenance, v1alpha1.VerdictOnPeakReview,
		} {
			t.Run(name+"/"+string(kind), func(t *testing.T) {
				t.Parallel()
				r, api, v := behind(t, kind, tc.cached, tc.live)
				c, err := reconcile(t, r, v)
				if err != nil || c == nil {
					t.Fatalf("Recorded = %+v, error %v", c, err)
				}
				counts := tc.reason == v1alpha1.ReasonRecorded
				if c.Reason != tc.reason || (c.Status == metav1.ConditionTrue) != counts {
					t.Errorf("Recorded = %+v, want %s", c, tc.reason)
				}
				if linked := v.Status.TargetUID == judgedUID && v.Status.TraceID == traceID; linked != counts {
					t.Errorf("status = %+v", v.Status)
				}
				if api.reads != tc.reads {
					t.Errorf("%d reads outside the cache, want %d", api.reads, tc.reads)
				}
			})
		}
	}
}

// The target is read again from the API server unless the caller gives a
// reader of its own.
func TestTheDefaultReaderIsTheAPIServers(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	skip := true
	mgr, err := ctrl.NewManager(&rest.Config{Host: "http://127.0.0.1:1"}, ctrl.Options{
		Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"}, Controller: config.Controller{SkipNameValidation: &skip},
	})
	if err != nil {
		t.Fatal(err)
	}
	own := &apiReader{}
	for name, tc := range map[string]struct{ given, want client.Reader }{
		"none given": {nil, mgr.GetAPIReader()}, "one given": {own, own},
	} {
		r := &Reconciler{Client: mgr.GetClient(), Reader: tc.given}
		if err := r.SetupWithManager(mgr); err != nil {
			t.Fatal(err)
		}
		if r.Reader != tc.want {
			t.Errorf("%s: the reader is %T", name, r.Reader)
		}
	}
}

// A failed read of the API server refuses nothing: it is an error, and the
// retry decides.
func TestFailedReadIsNoRefusal(t *testing.T) {
	t.Parallel()
	for name, cached := range map[string]v1alpha1.RunPhase{"not ended": v1alpha1.RunRunning, "not found": absent} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, api, v := behind(t, v1alpha1.VerdictOnInvestigation, cached, v1alpha1.RunCompleted)
			api.err = errors.New("the API server does not answer")
			if c, err := reconcile(t, r, v); !errors.Is(err, api.err) || c != nil {
				t.Fatalf("Recorded = %+v, error %v; want the read's error and no condition", c, err)
			}
			api.err = nil
			if c, err := reconcile(t, r, v); err != nil || c == nil || c.Reason != v1alpha1.ReasonRecorded {
				t.Errorf("after the retry: Recorded = %+v, error %v", c, err)
			}
		})
	}
}
