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
	"not modeled: memory that grows with the load inside a pod, pods' and nodes' start time, the HPA's 10 % tolerance, " +
	"the vertical autoscaler's lag, its memory bump after an out-of-memory kill, its recommender-wide caps and a margin set other than the default, " +
	"the cloud's capacity, quotas and pod addresses, and dependencies outside the scope"

const (
	// MaxMessageBytes bounds the message. A review holds up to 512 KiB of
	// results beside its floor, more than a model with a context of 200,000
	// tokens reads: 256 KiB is at most about 90,000 tokens of JSON, and
	// leaves room for the instructions, the agent's tool calls and its
	// answer.
	MaxMessageBytes = 256 << 10
	// fixedBytes is kept for what is not a fact: the titles, the counts of
	// what is not shown, the model's statement and the task.
	fixedBytes = 8 << 10
	// maxFloorBytes is what each of the floor's lists takes of it at most:
	// they are context for the agent, which writes nothing of them, and a
	// wide scope has a thousand lines.
	maxFloorBytes = 64 << 10
)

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
	"Blind spots, what was not read",
	"Notes on the projections",
	"Floor, the capacity each peak needs",
	"Workloads with no floor",
	"Previous review of each peak",
}

// facts writes a list, up to limit bytes.
func facts[T any](list []T, limit int) (section, error) {
	var s section
	for i, item := range list {
		raw, err := json.Marshal(item)
		if err != nil {
			return s, fmt.Errorf("write the review's facts: %w", err)
		}
		line := collect.Clean(string(raw))
		// With its newline.
		if limit -= len(line) + 1; limit < 0 {
			s.Left = len(list) - i
			break
		}
		s.Lines = append(s.Lines, line)
	}
	return s, nil
}

// Message renders the review's request to the agent (spec 19 §9), within
// MaxMessageBytes. The lists take their room in the order of what the agent
// needs most, so the previous reviews are cut first, then the floor, then
// the rest from its end; each says how many of its lines are not shown.
func Message(r Request) (string, error) {
	st := &r.Review.Status
	plan := st.Plan
	if plan == nil {
		plan = &v1alpha1.PeakPlan{}
	}
	var sections []section
	var failed error
	room := MaxMessageBytes - fixedBytes
	add := func(s section, err error) {
		s.Title = titles[len(sections)]
		sections = append(sections, s)
		for _, l := range s.Lines {
			room -= len(l) + 1
		}
		if failed == nil {
			failed = err
		}
	}
	add(facts(st.Peaks, room))
	add(facts(st.Verdicts, room))
	add(facts(st.Findings, room))
	add(facts(plan.Changes, room))
	add(facts(st.BlindSpots, room))
	add(facts(st.Notes, room))
	add(facts(plan.Floor, min(room, maxFloorBytes)))
	add(facts(plan.FloorIncomplete, min(room, maxFloorBytes)))
	add(facts(r.Previous, room))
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
