// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package intendant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/mcp/mcptest"
)

// aMap answers map_at with keys, and counts the entries read. entry and
// list, when set, answer for an entry and for the list instead.
type aMap struct {
	keys  []string
	list  func(ctx context.Context) (mcp.Result, error)
	entry func(ctx context.Context) (mcp.Result, error)
	reads atomic.Int32
}

func (m *aMap) Call(ctx context.Context, _ mcp.Endpoint, _ string, args map[string]any) (mcp.Result, error) {
	if key, one := args["key"]; one {
		m.reads.Add(1)
		if m.entry != nil {
			return m.entry(ctx)
		}
		return mcp.Result{Text: fmt.Sprintf(`{"key":%q,"revision":"r1"}`, key)}, nil
	}
	if m.list != nil {
		return m.list(ctx)
	}
	entries := make([]map[string]string, len(m.keys))
	for i, k := range m.keys {
		entries[i] = map[string]string{"key": k}
	}
	raw, err := json.Marshal(map[string]any{"revision": "r1", "entries": entries})
	return mcp.Result{Text: string(raw)}, err
}

func services(n int) []string {
	keys := make([]string, n)
	for i := range keys {
		keys[i] = fmt.Sprintf("service/s-%d", i)
	}
	return keys
}

// The Map is read whole up to its bounds, and not at all past one: the
// failure says which, and no entry is read when the list shows it.
func TestReadMapBounds(t *testing.T) {
	if !strings.Contains(failMapSize, fmt.Sprintf("%d at most", maxMapEntries)) {
		t.Errorf("%q does not say %d", failMapSize, maxMapEntries)
	}
	tooLong := func(context.Context) (mcp.Result, error) {
		return mcp.Result{}, fmt.Errorf("tools/call: %w", mcp.ErrCoachBody)
	}
	longest := "service/" + strings.Repeat("a", v1alpha1.EntityKeyMaxLength-len("service/"))
	hung := func(ctx context.Context) (mcp.Result, error) {
		<-ctx.Done()
		return mcp.Result{}, ctx.Err()
	}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	for name, tc := range map[string]struct {
		run   context.Context
		m     *aMap
		class string // "": read whole
		reads bool
	}{
		"as many entries as the bound":  {t.Context(), &aMap{keys: services(maxMapEntries)}, "", true},
		"one more":                      {t.Context(), &aMap{keys: services(maxMapEntries + 1)}, failMapSize, false},
		"a key of no type":              {t.Context(), &aMap{keys: []string{"service/a", "thing/b"}}, failMapKey, false},
		"a key with a path":             {t.Context(), &aMap{keys: []string{"service/../b"}}, failMapKey, false},
		"an empty key":                  {t.Context(), &aMap{keys: []string{""}}, failMapKey, false},
		"a key too long":                {t.Context(), &aMap{keys: []string{"service/" + strings.Repeat("a", v1alpha1.EntityKeyMaxLength)}}, failMapKey, false},
		"an entry past its bound":       {t.Context(), &aMap{keys: services(1), entry: tooLong}, failMapEntry + "service/s-0", true},
		"one with the longest key":      {t.Context(), &aMap{keys: []string{longest}, entry: tooLong}, failMapEntry + longest, true},
		"a list past its bound":         {t.Context(), &aMap{list: tooLong}, failMapSize, false},
		"an entry that never answers":   {t.Context(), &aMap{keys: services(1), entry: hung}, failMapTime, true},
		"the operator stopping instead": {stopped, &aMap{keys: services(1), entry: hung}, failMap, true},
	} {
		t.Run(name, func(t *testing.T) {
			by := time.Now().Add(time.Minute)
			if tc.class == failMapTime {
				by = time.Now().Add(50 * time.Millisecond)
			}
			idx, err := readMap(tc.run, tc.m, mcp.Endpoint{}, testStart, by)
			if (tc.m.reads.Load() > 0) != tc.reads {
				t.Errorf("%d entries read", tc.m.reads.Load())
			}
			if tc.class == "" {
				if err != nil || len(idx.entries) != len(tc.m.keys) || idx.entries[len(idx.entries)-1].Key != tc.m.keys[len(tc.m.keys)-1] {
					t.Errorf("%d entries of %d, %v", len(idx.entries), len(tc.m.keys), err)
				}
				return
			}
			if f, ok := errors.AsType[failed](err); !ok || f.class != tc.class || len(idx.entries) != 0 {
				t.Errorf("%d entries, %v; want %q", len(idx.entries), err, tc.class)
			}
		})
	}
}

// A survey that fails on an entry of the longest key names the whole key in
// its status.
func TestSurveyNamesTheLongestKey(t *testing.T) {
	longest := "service/" + strings.Repeat("a", v1alpha1.EntityKeyMaxLength-len("service/"))
	in := newIntendant("keeper", nil)
	p := &v1alpha1.TakeCarePlatform{Name: "platform", Namespace: ns}
	p.Status.GatewayURL = "http://gateway.test"
	conn := &v1alpha1.TakeCareConnector{Name: connMap, Namespace: ns}
	conn.Spec.Types = []v1alpha1.ConnectorType{v1alpha1.ConnectorMap}
	conn.Status.Tools = []v1alpha1.ToolStatus{{Name: mcp.MapListTool, Class: v1alpha1.ToolRead}}
	conn.Status.Conditions = []metav1.Condition{{Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue}}
	s := phased("survey", in.Name, v1alpha1.RunQueued, testStart)
	c := fakeClient(t, interceptor.Funcs{}, in, p, conn, s)
	caller := &aMap{keys: []string{longest}, entry: func(context.Context) (mcp.Result, error) { return mcp.Result{}, mcp.ErrCoachBody }}
	w := &Runner{Client: c, Reader: c, Caller: caller, Now: func() time.Time { return testStart }}
	w.run(t.Context(), s)
	if got := survey(t, c, client.ObjectKeyFromObject(s)); got.Phase != v1alpha1.RunFailed || got.Reason != failMapEntry+longest {
		t.Errorf("%s: %q", got.Phase, got.Reason)
	}
}

// An entry that every other one of a Map at its bound points to, by keys of
// the longest, is read through the operator's own client; one past the bound
// of an entry fails the survey, which names it.
func TestReadMapHub(t *testing.T) {
	const hub = "environment/prod"
	inbound := make([]string, maxMapEntries-1)
	for i := range inbound {
		inbound[i] = fmt.Sprintf("compute/%0*d", v1alpha1.EntityKeyMaxLength-len("compute/"), i)
	}
	for name, tc := range map[string]struct {
		entry map[string]any
		want  string // the failure's start, "" for none
	}{
		"as many as the Map's bound": {map[string]any{"inbound": map[string]any{"deployedIn": inbound}}, ""},
		"past an entry's bound":      {map[string]any{"lastSeen": strings.Repeat("x", 4<<20)}, failMapEntry + hub + ": "},
	} {
		t.Run(name, func(t *testing.T) {
			tc.entry["key"], tc.entry["revision"] = hub, "r1"
			raw, err := json.Marshal(tc.entry)
			if err != nil {
				t.Fatal(err)
			}
			srv := mcptest.Start(t, mcptest.ToolSpec{Name: mcp.MapListTool, ReadOnly: true, Handle: func(args map[string]any) (string, any, bool) {
				if _, one := args["key"]; one {
					return string(raw), nil, false
				}
				return fmt.Sprintf(`{"revision":"r1","entries":[{"key":%q}]}`, hub), nil, false
			}})
			ep := mcp.Endpoint{URL: srv.URL, Types: []v1alpha1.ConnectorType{v1alpha1.ConnectorMap}, ReadTools: map[string]bool{mcp.MapListTool: true}}
			idx, err := readMap(t.Context(), &mcp.Client{HTTP: &http.Client{Timeout: time.Minute}}, ep, testStart, time.Now().Add(time.Minute))
			if tc.want == "" && (err != nil || len(idx.entries) != 1 || idx.entries[0].Key != hub) {
				t.Errorf("%d bytes: %d entries, %v", len(raw), len(idx.entries), err)
			}
			if tc.want != "" && (err == nil || !strings.HasPrefix(err.Error(), tc.want)) {
				t.Errorf("%d bytes: %v, want %q", len(raw), err, tc.want)
			}
		})
	}
}
