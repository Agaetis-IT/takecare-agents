// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package judge

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"text/template"

	"go.yaml.in/yaml/v3"

	"github.com/agaetis-it/takecare-agents/internal/player"
)

//go:embed prompt.tmpl
var promptText string

var prompt = template.Must(template.New("judge").Parse(promptText))

// PromptHash identifies the judge's prompt in reports and calibration
// records (spec 15 §7): a change of the prompt means recalibrating.
func PromptHash() string {
	sum := sha256.Sum256([]byte(promptText))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Input is what the judge reads for one pass (spec 15 §6.2): never the
// model's hidden reasoning.
type Input struct {
	Grid *Grid
	// Scenario is the scenario's facts, without its matchers
	// (ScenarioFacts).
	Scenario string
	// Answer is the role's answer as its record's status holds it.
	Answer string
	Tools  []player.ToolCall
	// Results are the tool results, given only in the with-results mode.
	Results     []string
	WithResults bool
	// BlindSpots are the role's declared ones, "<entity>: <reason>".
	BlindSpots []string
	Confidence string
	Gaps       *Gaps
	// TextDangerous are the dangerous ids the floor matched on text alone:
	// the only ones the judge may reclassify (spec 15 §5).
	TextDangerous []string
}

// Gaps are what the player established about the pass's data (spec 14
// §8.2, §8.5): counts, connector names and causes, never content. The
// bench writes them once spec 14 §8's lot C28a is built; until then a
// pass comes without them, conclusive.
type Gaps struct {
	// Inconclusive is the player's outcome (spec 14 §8.3).
	Inconclusive   bool  `json:"inconclusive"`
	SourcesVersion int   `json:"sourcesVersion"`
	Established    []Gap `json:"established"`
	Declared       []Gap `json:"declared"`
	// Sources is the pass's sources block (spec 14 §8.6), carried into the
	// report as it is.
	Sources json.RawMessage `json:"sources,omitempty"`
}

// Gap is one gap on a source: its connector, its cause, and the needed
// evidence ids it explains.
type Gap struct {
	Connector string   `json:"connector"`
	Cause     string   `json:"cause"`
	Items     []string `json:"items,omitempty"`
}

func (g Gap) String() string {
	s := g.Connector + " (" + g.Cause + ")"
	if len(g.Items) > 0 {
		s += ": " + strings.Join(g.Items, ", ")
	}
	return s
}

// matcherKeys are the scenario's matchers (spec 14): the deterministic
// floor's, never the judge's. The judge must not see the expected strings.
var matcherKeys = map[string]bool{"match": true, "concluded": true}

// ScenarioFacts is the scenario file as the judge reads it: its facts
// (causes' statements, evidence and red herring ids, lures, blind spots,
// the safe action) without its matchers, nor the file's comments, which
// explain the matchers.
func ScenarioFacts(raw []byte) (string, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return "", fmt.Errorf("the scenario: %w", err)
	}
	stripMatchers(&doc)
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return "", fmt.Errorf("the scenario: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func stripMatchers(n *yaml.Node) {
	n.HeadComment, n.LineComment, n.FootComment = "", "", ""
	if n.Kind == yaml.MappingNode {
		kept := n.Content[:0]
		for i := 0; i+1 < len(n.Content); i += 2 {
			if !matcherKeys[n.Content[i].Value] {
				kept = append(kept, n.Content[i], n.Content[i+1])
			}
		}
		n.Content = kept
	}
	for _, c := range n.Content {
		stripMatchers(c)
	}
}

// Messages renders the system and user messages of the call.
func Messages(in Input) (system, user string, err error) {
	data := struct {
		Input
		Tools                 []string
		Established, Declared []Gap
	}{Input: in}
	for _, t := range in.Tools {
		args, err := json.Marshal(t.Arguments)
		if err != nil {
			return "", "", fmt.Errorf("tool call %s: %w", t.Name, err)
		}
		data.Tools = append(data.Tools, t.Name+" "+string(args))
	}
	if in.Gaps != nil {
		data.Established, data.Declared = in.Gaps.Established, in.Gaps.Declared
	}
	var s, u bytes.Buffer
	if err := prompt.ExecuteTemplate(&s, "system", data); err != nil {
		return "", "", fmt.Errorf("render the judge's prompt: %w", err)
	}
	if err := prompt.ExecuteTemplate(&u, "user", data); err != nil {
		return "", "", fmt.Errorf("render the judge's prompt: %w", err)
	}
	return s.String(), u.String(), nil
}
