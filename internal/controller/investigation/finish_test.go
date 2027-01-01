// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package investigation

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.opentelemetry.io/otel/trace/noop"
	"k8s.io/apimachinery/pkg/types"
	kevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/runs"
	"github.com/agaetis-it/takecare-agents/internal/usage"
)

// reporting gives the only record's Doc a report connector at address.
func reporting(t *testing.T, api client.Client, address string) *v1alpha1.TakeCareDoc {
	t.Helper()
	conn := &v1alpha1.TakeCareConnector{Name: reportConn, Namespace: ns}
	conn.Spec.Types, conn.Spec.MCP.URL = []v1alpha1.ConnectorType{v1alpha1.ConnectorReport}, address
	conn.Spec.Report = &v1alpha1.ReportSpec{Adapter: adapterLog, Destinations: []v1alpha1.Destination{{Name: onCall, Target: "#ends"}}}
	if err := api.Create(t.Context(), conn); err != nil {
		t.Fatal(err)
	}
	var d v1alpha1.TakeCareDoc
	if err := api.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: docName}, &d); err != nil {
		t.Fatal(err)
	}
	d.Spec.Connectors.Report, d.Spec.Report = reportConn, v1alpha1.ReportDestinations{Apprentice: onCall, Practitioner: onCall}
	if err := api.Update(t.Context(), &d); err != nil {
		t.Fatal(err)
	}
	return &d
}

func completedUnpublished(s *v1alpha1.TakeCareInvestigationStatus) {
	s.Phase, s.Attempts, s.Diagnosis = v1alpha1.PhaseCompleted, 1, diagnosis
}

// started runs the worker until the returned function stops it.
func started(t *testing.T, w *Worker) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Start(ctx) }()
	eventually(t, "the resume done", w.resumed.Load)
	return func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not in time: %s", what)
		}
	}
}

// lostPublication is a client whose first write of a publication fails,
// not applied.
type lostPublication struct {
	client.Client
	left *int
}

func (c lostPublication) Status() client.SubResourceWriter {
	return lostPublicationStatus{c.Client.Status(), c.left}
}

type lostPublicationStatus struct {
	client.SubResourceWriter
	left *int
}

func (s lostPublicationStatus) Patch(ctx context.Context, obj client.Object, p client.Patch, opts ...client.SubResourcePatchOption) error {
	if inv, ok := obj.(*v1alpha1.TakeCareInvestigation); ok && inv.Status.Published != nil && *s.left > 0 {
		*s.left--
		return errors.New("the API server did not answer")
	}
	return s.SubResourceWriter.Patch(ctx, obj, p, opts...)
}

// A record found Completed and unpublished while the worker runs, held by
// nobody, is published once: however many times it is handed over, from an
// old copy too, and when its publication's own record was lost.
func TestALeftEndIsPublishedOnce(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		lost    int // writes of the publication that fail
		noDoc   bool
		posts   int
		because string
	}{
		"left":                  {posts: 1},
		"its record lost once":  {lost: 1, posts: 1},
		"its record lost twice": {lost: 2, posts: 1},
		"its Doc gone":          {noDoc: true, because: "status only: the Doc no longer exists"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			poster := &fakePoster{}
			var api client.Client
			got := runOne(t, &fakeRuns{traces: map[string]string{}}, func(w *Worker) {
				api = w.Client
				d := reporting(t, api, reportURL)
				rewrite(t, api, func(s *v1alpha1.TakeCareInvestigationStatus) { s.Phase = v1alpha1.PhaseDropped }) // nothing to resume
				left := tc.lost
				w.Client, w.Reader, w.Accounting = lostPublication{api, &left}, api, Accounting{Poster: poster, Backoff: time.Millisecond}
				stop := started(t, w)
				defer stop()
				old := rewrite(t, api, completedUnpublished)
				if tc.noDoc {
					if err := api.Delete(t.Context(), d); err != nil {
						t.Fatal(err)
					}
				}
				key := client.ObjectKeyFromObject(&old)
				r := &Reconciler{Client: behind{Client: api, cache: fakeAPI(t, &old)}, Reader: api, Recorder: kevents.NewFakeRecorder(10), Queue: runs.NewQueue(0), Runs: w}
				for range tc.lost + 3 {
					var wg sync.WaitGroup
					for range 4 {
						wg.Go(func() {
							if res, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil || res.RequeueAfter <= 0 {
								t.Errorf("%+v, %v: want it looked at again", res, err)
							}
						})
					}
					wg.Wait()
					eventually(t, "the record let go", func() bool { return !w.InFlight(key) })
				}
			})
			if p := got.Status.Published; len(poster.calls) != tc.posts || p == nil || !p.OK || p.Reason != tc.because {
				t.Errorf("%d posts, publication %+v; want %d", len(poster.calls), p, tc.posts)
			}
			if c := got.Status.Conditions; len(c) != 1 || c[0].Message != v1alpha1.MessageEndNotRecorded {
				t.Errorf("conditions %+v, want the usage unknown: %s", c, v1alpha1.MessageEndNotRecorded)
			}
		})
	}
}

// handed counts the records handed to the worker, and those it is to forget.
type handed struct {
	holdSet
	n, forgotten int
}

func (h *handed) Finish(types.NamespacedName) { h.n++ }

func (h *handed) Forget(types.NamespacedName) { h.forgotten++ }

// Only a Doc's completed record, unpublished and not held, is handed over.
func TestOnlyALeftEndIsHandedOver(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(*v1alpha1.TakeCareInvestigation)
		held   bool
		n      int
	}{
		"left":      {n: 1},
		"held":      {held: true},
		"published": {change: func(i *v1alpha1.TakeCareInvestigation) { i.Status.Published = &v1alpha1.Publication{OK: true} }},
		"failed":    {change: func(i *v1alpha1.TakeCareInvestigation) { i.Status.Phase = v1alpha1.PhaseFailed }},
		"another role's": {change: func(i *v1alpha1.TakeCareInvestigation) {
			i.Spec.RoleRef.Kind = v1alpha1.KindTakeCareGuide
		}},
	} {
		t.Run(name, func(t *testing.T) {
			inv := freshRecord(v1alpha1.PhaseCompleted)
			if tc.change != nil {
				tc.change(inv)
			}
			h := &handed{holdSet: holdSet{inv.Name: tc.held}}
			r := &Reconciler{Client: fakeAPI(t, inv), Queue: runs.NewQueue(0), Runs: h}
			if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(inv)}); err != nil || h.n != tc.n {
				t.Errorf("handed over %d times, want %d, error %v", h.n, tc.n, err)
			}
		})
	}
}

// A write decided on one record is not made on another of its name, nor on
// that record once it moved on.
func TestAWriteIsOfItsRecord(t *testing.T) {
	t.Parallel()
	mine := freshRecord(v1alpha1.PhaseRunning)
	mine.UID, mine.Status.Attempts = "mine", 1
	ended := mine.DeepCopy()
	ended.Status.Phase = v1alpha1.PhaseCompleted
	d := &v1alpha1.TakeCareDoc{Name: docName, Namespace: ns}
	source := &fakeUsage{}
	for name, write := range map[string]struct {
		of *v1alpha1.TakeCareInvestigation
		do func(w *Worker)
	}{
		"its task": {mine, func(w *Worker) { _ = w.recorder(mine)(t.Context(), "task") }},
		"its end": {mine, func(w *Worker) {
			w.finish(t.Context(), mine.DeepCopy(), d, noop.Span{}, runs.Outcome{Outcome: engine.OutcomeFailed})
		}},
		"its usage": {ended, func(w *Worker) {
			w.account(t.Context(), ended.DeepCopy(), d, &meter{source: source, start: usage.Counters{}})
		}},
		"its publication": {ended, func(w *Worker) { w.publish(t.Context(), ended.DeepCopy(), d, noop.Span{}, nil) }},
	} {
		for to, change := range map[string]func(*v1alpha1.TakeCareInvestigation){
			"itself":                 func(*v1alpha1.TakeCareInvestigation) {},
			"another of its name":    func(i *v1alpha1.TakeCareInvestigation) { i.UID = "another" },
			"itself, once timed out": func(i *v1alpha1.TakeCareInvestigation) { i.Status.Phase = v1alpha1.PhaseTimedOut },
		} {
			t.Run(name+" on "+to, func(t *testing.T) {
				stored := write.of.DeepCopy()
				change(stored)
				api := fakeAPI(t, stored)
				read := func() v1alpha1.TakeCareInvestigationStatus {
					var got v1alpha1.TakeCareInvestigation
					if err := api.Get(t.Context(), client.ObjectKeyFromObject(stored), &got); err != nil {
						t.Fatal(err)
					}
					return got.Status
				}
				before := read()
				write.do(&Worker{Client: api, Recorder: kevents.NewFakeRecorder(10), GateRetry: time.Millisecond})
				if wrote := !cmp.Equal(before, read()); wrote != (to == "itself") {
					t.Errorf("written: %t", wrote)
				}
			})
		}
	}
}

// A resumed run whose Doc is gone fails its record, unless the record
// moved to another attempt meanwhile.
func TestAResumedRunWithoutItsDoc(t *testing.T) {
	t.Parallel()
	for name, attempts := range map[string]int32{"at its attempt": 1, "at another": 2} {
		t.Run(name, func(t *testing.T) {
			got := runOne(t, &fakeRuns{traces: map[string]string{}}, func(w *Worker) {
				api := w.Client
				inv := rewrite(t, api, func(s *v1alpha1.TakeCareInvestigationStatus) { s.Phase, s.Attempts = v1alpha1.PhaseRunning, 1 })
				if err := api.Delete(t.Context(), &v1alpha1.TakeCareDoc{Name: docName, Namespace: ns}); err != nil {
					t.Fatal(err)
				}
				w.Reader = &onRead{Client: api, doc: true, then: func() {
					rewrite(t, api, func(s *v1alpha1.TakeCareInvestigationStatus) { s.Attempts = attempts })
				}}
				if err := w.drive(t.Context(), run{key: client.ObjectKeyFromObject(&inv), resumed: true}); err != nil {
					t.Error(err)
				}
			})
			if failed := got.Status.Phase == v1alpha1.PhaseFailed; failed != (attempts == 1) {
				t.Errorf("the record is %s: %s", got.Status.Phase, got.Status.Reason)
			}
		})
	}
}

// Whether a record is still to publish is read from the API server: the
// cache may not hold its end yet, or not its publication.
func TestAPublicationIsDecidedOnAFreshRead(t *testing.T) {
	t.Parallel()
	for name, published := range map[string]bool{"the cache has no end": false, "the cache has no publication": true} {
		t.Run(name, func(t *testing.T) {
			poster := &fakePoster{}
			runOne(t, &fakeRuns{traces: map[string]string{}}, func(w *Worker) {
				api := w.Client
				d := reporting(t, api, reportURL)
				cached := rewrite(t, api, func(s *v1alpha1.TakeCareInvestigationStatus) {
					if published {
						completedUnpublished(s)
					}
				})
				stored := rewrite(t, api, func(s *v1alpha1.TakeCareInvestigationStatus) {
					completedUnpublished(s)
					if published {
						s.Published = &v1alpha1.Publication{OK: true}
					}
				})
				var conn v1alpha1.TakeCareConnector
				if err := api.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: reportConn}, &conn); err != nil {
					t.Fatal(err)
				}
				w.Client, w.Reader = behind{Client: api, cache: fakeAPI(t, &cached, d, &conn)}, api
				w.Accounting = Accounting{Poster: poster, Backoff: time.Millisecond}
				w.publish(t.Context(), &stored, d, noop.Span{}, nil)
			})
			if posted := len(poster.calls) == 1; posted == published {
				t.Errorf("%d posts", len(poster.calls))
			}
		})
	}
}

// A publication that fails is recorded and said without the report
// connector's address as written.
func TestAFailedPublicationDoesNotShowTheAddress(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ address, want string }{
		"a server not reached": {"http://127.0.0.1:1/mcp", "connect at http://127.0.0.1:1/mcp: the connection was refused"},
		"a refused address":    {"http://someone:hunter@127.0.0.1:1/mcp?key=hunter", "with no user, password, query or fragment"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := kevents.NewFakeRecorder(10)
			got := runOne(t, &fakeRuns{traces: map[string]string{}}, func(w *Worker) {
				d := reporting(t, w.Client, tc.address)
				inv := rewrite(t, w.Client, completedUnpublished)
				w.Recorder = rec
				w.Accounting = Accounting{Poster: &mcp.Client{HTTP: &http.Client{Timeout: 5 * time.Second}}, Backoff: time.Millisecond}
				w.publish(t.Context(), &inv, d, noop.Span{}, nil)
			})
			if p := got.Status.Published; p == nil || p.OK || !strings.HasSuffix(p.Reason, tc.want) || strings.Contains(p.Reason, "hunter") {
				t.Errorf("publication %+v, want %q", p, tc.want)
			}
			if e := <-rec.Events; !strings.Contains(e, "PublicationFailed") || !strings.Contains(e, tc.want) || strings.Contains(e, "hunter") {
				t.Errorf("event %q", e)
			}
		})
	}
}

// The reconciler may ask whether a record runs while the worker starts:
// the race detector's to see.
func TestInFlightWhileTheWorkerStarts(t *testing.T) {
	t.Parallel()
	w := &Worker{Client: fakeAPI(t), Queue: runs.NewQueue(0)}
	asking, asked := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(asked)
		_ = w.InFlight(types.NamespacedName{Name: "doc-any"})
		close(asking)
		for !w.resumed.Load() {
			_ = w.InFlight(types.NamespacedName{Name: "doc-any"})
		}
	}()
	<-asking // or the worker may be started before the first question
	stop := started(t, w)
	<-asked
	stop()
}
