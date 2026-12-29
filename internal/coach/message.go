// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coach

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"text/template"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/coach/collect"
)

//go:embed message.tmpl
var messageSource string

var message = template.Must(template.New("message.tmpl").Parse(messageSource))

// Statement is what the model of the needs says of itself (spec 19 §5), in
// the agent's message.
const Statement = "CPU and pods follow the declared load; memory per container follows it on a fixed workload and stays as measured when pods are added; " +
	"a vertical autoscaler raises a request toward the projected use plus its default 15 % margin, within its bounds; " +
	"node autoscaling counts up to the bounds the cluster shows; " +
	"pod addresses are counted from each node's pod range, which some network plugins do not use; " +
	"a review without the node layer says the nodes were not checked; " +
	"a saturated baseline under-states the need; " +
	"not modelled: memory that grows with the load inside a pod, pods' and nodes' start time, the HPA's 10 % tolerance, " +
	"the vertical autoscaler's lag, its memory bump after an out-of-memory kill, its recommender-wide caps and a margin set other than the default, " +
	"the cloud's capacity, quotas and pod addresses, and dependencies outside the scope"

// maxFloorBytes is what the floor's lines take of the message: they are
// context for the agent, which writes nothing of them, and a wide scope has
// a thousand. The findings, changes and blind spots are all given.
const maxFloorBytes = 64 << 10

// Previous is the last completed review of a peak: its verdict and its
// findings' ids, read from the operator's own records, never its texts.
type Previous struct {
	Peak     v1alpha1.PeakName    `json:"peak"`
	Review   string               `json:"review"`
	Started  *metav1.Time         `json:"started,omitempty"`
	Verdict  v1alpha1.PeakVerdict `json:"verdict,omitempty"`
	Findings []string             `json:"findings"`
}

// Request is what one review asks the agent.
type Request struct {
	// Review holds what the collector found in its status.
	Review *v1alpha1.TakeCarePeakReview
	// Level is the level the review runs at.
	Level    v1alpha1.Level
	Previous []Previous
}

// section is one list of facts, a JSON object per line; Left counts those
// not shown.
type section struct {
	Title string
	Lines []string
	Left  int
}

// titles are the lists' titles, in the message's order.
var titles = [...]string{
	"Peaks, with the baseline each was read from",
	"Verdicts",
	"Findings, the worst first",
	"Changes that would close them",
	"Floor, the capacity each peak needs",
	"Workloads with no floor",
	"Blind spots, what was not read",
	"Notes on the projections",
	"Previous review of each peak",
}

// facts writes a list, up to limit bytes; zero for no limit.
func facts[T any](list []T, limit int) (section, error) {
	var s section
	used := 0
	for i, item := range list {
		raw, err := json.Marshal(item)
		if err != nil {
			return s, fmt.Errorf("write the review's facts: %w", err)
		}
		if used += len(raw); limit > 0 && used > limit {
			s.Left = len(list) - i
			break
		}
		s.Lines = append(s.Lines, collect.Clean(string(raw)))
	}
	return s, nil
}

// Message renders the review's request to the agent (spec 19 §9).
func Message(r Request) (string, error) {
	st := &r.Review.Status
	plan := st.Plan
	if plan == nil {
		plan = &v1alpha1.PeakPlan{}
	}
	var sections []section
	var failed error
	add := func(s section, err error) {
		s.Title = titles[len(sections)]
		sections = append(sections, s)
		if failed == nil {
			failed = err
		}
	}
	add(facts(st.Peaks, 0))
	add(facts(st.Verdicts, 0))
	add(facts(st.Findings, 0))
	add(facts(plan.Changes, 0))
	add(facts(plan.Floor, maxFloorBytes))
	add(facts(plan.FloorIncomplete, maxFloorBytes))
	add(facts(st.BlindSpots, 0))
	add(facts(st.Notes, 0))
	add(facts(r.Previous, 0))
	if failed != nil {
		return "", failed
	}
	started := r.Review.CreationTimestamp
	if st.StartedAt != nil {
		started = *st.StartedAt
	}
	var out bytes.Buffer
	if err := message.Execute(&out, map[string]any{
		"Trigger": string(r.Review.Spec.Trigger), "Name": r.Review.Name, "Started": started.UTC().Format(time.RFC3339),
		"Level": string(r.Level), "Sections": sections, "Statement": Statement,
	}); err != nil {
		return "", fmt.Errorf("render the peak review's message: %w", err)
	}
	return out.String(), nil
}
