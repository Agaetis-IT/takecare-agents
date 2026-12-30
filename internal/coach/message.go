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
	// maxRecordsBytes is what the records of the last peaks take together,
	// each an equal share: one alone may hold MaxPastPeakRecordBytes, half
	// the message.
	maxRecordsBytes = 64 << 10
)

// Previous is the last completed review of a peak: its verdict and its
// findings' ids, read from the operator's own records, never its texts.
// LeftOut counts the findings on a namespace the scope no longer has.
type Previous struct {
	Peak     v1alpha1.PeakName    `json:"peak"`
	Review   string               `json:"review"`
	Started  *metav1.Time         `json:"started,omitempty"`
	Verdict  v1alpha1.PeakVerdict `json:"verdict,omitempty"`
	Findings []string             `json:"findings"`
	LeftOut  int                  `json:"findingsLeftOut,omitempty"`
}

// Request is what one review asks the agent.
type Request struct {
	// Review holds what the collector found in its status.
	Review *v1alpha1.TakeCarePeakReview
	// Level is the level the review runs at.
	Level    v1alpha1.Level
	Previous []Previous
	// Records are what the operator kept of the last peak of each one's
	// name, none for a peak without one.
	Records []v1alpha1.PastPeakRecord
	// RecordsLeftOut are the peaks whose last record covers a namespace the
	// scope no longer has: the message says so, without its name.
	RecordsLeftOut []v1alpha1.PeakName
}

// scopeChanged is why a record is left out, in the agent's message.
const scopeChanged = "a record exists and is not given: the Coach's scope changed since"

// leftOut stands for a record that is not given.
type leftOut struct {
	Peak v1alpha1.PeakName `json:"peak"`
	Why  string            `json:"recordLeftOut"`
}

// leftOutBytes is the most a leftOut takes with its newline: a peak's name
// has at most 40 characters.
const leftOutBytes = 160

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
	"Record of the last peak of the same name",
}

// facts writes a list, up to most bytes of facts and, with their newlines,
// to the room left.
func facts[T any](list []T, most, room int) (section, error) {
	var s section
	used := 0
	for i, item := range list {
		raw, err := json.Marshal(item)
		if err != nil {
			return s, fmt.Errorf("write the review's facts: %w", err)
		}
		line := collect.Clean(string(raw))
		if used += len(line); used > most || used+i+1 > room {
			s.Left = len(list) - i
			break
		}
		s.Lines = append(s.Lines, line)
	}
	return s, nil
}

// shared are the peaks whose record is left out, then the records, each
// within an equal share of the room left and its newline. They hold names and
// values read from the clusters: facts writes them as it does the others.
func shared(peaks []v1alpha1.PeakName, records []v1alpha1.PastPeakRecord, room int) []any {
	out := make([]any, 0, len(peaks)+len(records))
	for _, p := range peaks {
		out = append(out, leftOut{Peak: p, Why: scopeChanged})
	}
	room -= len(peaks) * leftOutBytes
	for _, rec := range records {
		out = append(out, collect.Capped(rec, room/len(records)-1))
	}
	return out
}

// Message renders the review's request to the agent (spec 19 §9), within
// MaxMessageBytes. The lists take their room in the order of what the agent
// needs most, not in the message's: the records of the last peaks are cut
// first, then the previous reviews, the floor, the notes, the blind spots,
// the changes and the findings; each says how many of its lines are not
// shown, and a record how much of its own lists.
func Message(r Request) (string, error) {
	st := &r.Review.Status
	plan := st.Plan
	if plan == nil {
		plan = &v1alpha1.PeakPlan{}
	}
	var sections [len(titles)]section
	var failed error
	room := MaxMessageBytes - fixedBytes
	// put fills the section of the i-th title.
	put := func(i int) func(section, error) {
		return func(s section, err error) {
			s.Title = titles[i]
			sections[i] = s
			for _, l := range s.Lines {
				room -= len(l) + 1
			}
			if failed == nil {
				failed = err
			}
		}
	}
	put(0)(facts(st.Peaks, room, room))
	put(1)(facts(st.Verdicts, room, room))
	put(2)(facts(st.Findings, room, room))
	put(3)(facts(plan.Changes, room, room))
	put(6)(facts(st.BlindSpots, room, room))
	put(7)(facts(st.Notes, room, room))
	put(4)(facts(plan.Floor, maxFloorBytes, room))
	put(5)(facts(plan.FloorIncomplete, maxFloorBytes, room))
	put(8)(facts(r.Previous, room, room))
	put(9)(facts(shared(r.RecordsLeftOut, r.Records, min(maxRecordsBytes, room)), maxRecordsBytes, room))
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
