// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package roleagent holds what every agent role decides the same way about
// its engine agent: which platform model it uses, the engine's model
// configuration that reaches it through the role's model route (spec 01,
// ADR 0004), and which tools of a connector the agent is given (spec 05).
// The roles keep their own conditions, messages and naming.
package roleagent

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/controller/platform"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
	"github.com/agaetis-it/takecare-agents/internal/routes"
)

// Why a role's model cannot be resolved.
const (
	ReasonPlatformMissing = "PlatformMissing"
	ReasonModelUnknown    = "ModelUnknown"
)

// Model returns the platform model a role uses: the one it names, else the
// platform's first. When it cannot be resolved, name is empty and reason
// and message say why.
func Model(p *v1alpha1.TakeCarePlatform, want *v1alpha1.ModelRef) (name, reason, message string) {
	if p == nil {
		return "", ReasonPlatformMissing, "no TakeCarePlatform"
	}
	if len(p.Spec.Models) == 0 {
		return "", ReasonModelUnknown, "the platform declares no model"
	}
	name = p.Spec.Models[0].Name
	if want != nil {
		name = want.Name
	}
	if !slices.ContainsFunc(p.Spec.Models, func(m v1alpha1.ModelSpec) bool { return m.Name == name }) {
		return "", ReasonModelUnknown, fmt.Sprintf("spec.model names %s, which the platform does not declare", name)
	}
	return name, "", ""
}

// ModelConfig is the engine's model configuration of a role's agent: the
// platform model's identifier, reached through the role's own model route,
// with the engine's dummy key. model must be one the platform declares
// (Model resolved it).
func ModelConfig(p *v1alpha1.TakeCarePlatform, role routes.Role, model, name, namespace string, labels map[string]string) engine.Model {
	return ModelConfigAt(p, role, model, name, namespace, labels, p.Status.GatewayURL)
}

// ModelConfigAt is ModelConfig with the gateway reached at base: the Bib
// sidecar's loopback address for an agent that carries it (ADR 0030), on
// the same path.
func ModelConfigAt(p *v1alpha1.TakeCarePlatform, role routes.Role, model, name, namespace string, labels map[string]string, base string) engine.Model {
	i := slices.IndexFunc(p.Spec.Models, func(m v1alpha1.ModelSpec) bool { return m.Name == model })
	return engine.Model{
		Name: name, Namespace: namespace, Model: p.Spec.Models[i].Model,
		GatewayURL:     base + routes.ModelPath(role, model) + "/v1",
		DummyKeySecret: platform.DummyKeySecretName, DummyKeyField: platform.DummyKeyField,
		Labels: labels,
	}
}

// Tools are a connector's tools an agent is given: its read tools, a
// content tool only when the role lists it in contentTools. withheld are
// the content tools left out. Both are sorted.
func Tools(c *v1alpha1.TakeCareConnector, contentTools []string) (read, withheld []string) {
	for _, tool := range c.Status.Tools {
		switch {
		case tool.Class != v1alpha1.ToolRead:
		case tool.Content && !slices.Contains(contentTools, tool.Name):
			withheld = append(withheld, tool.Name)
		default:
			read = append(read, tool.Name)
		}
	}
	slices.Sort(read)
	slices.Sort(withheld)
	return read, withheld
}

// GivenTool says whether one of the connectors of namespace named gives
// the agent of role a tool: one of Tools, unless the equipment list leaves
// the connector out. A connector that does not exist gives none.
func GivenTool(ctx context.Context, c client.Client, role v1alpha1.EquipmentRole, namespace string, names, contentTools []string) (bool, error) {
	if len(names) == 0 {
		return false, nil // the list is not read for nothing
	}
	res, err := equipment.Equip(ctx, c, role, "", namespace, names)
	if err != nil {
		return false, err
	}
	for _, name := range names {
		var conn v1alpha1.TakeCareConnector
		if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &conn); client.IgnoreNotFound(err) != nil {
			return false, fmt.Errorf("get connector %s: %w", name, err)
		}
		if read, _ := Tools(&conn, contentTools); len(read) > 0 && !res.LeftOut(name) {
			return true, nil
		}
	}
	return false, nil
}

// The scope's sentences the roles' renderings share: in the instructions,
// one sentence per namespace and entity; in a run's message, one line. They
// are parts of the instruction set of each role that uses them (spec 18
// §3.3).
const (
	ScopeNamespace = "The namespace `%s`."
	ScopeEntity    = "The entity `%s`."
	LineNamespace  = "the namespace "
	LineEntity     = "the entity "
	LineNone       = "none"
)

// ScopeSentences are the scope in the instructions' form.
func ScopeSentences(scope v1alpha1.Scope) []string {
	in := make([]string, 0, len(scope.Namespaces)+len(scope.Entities))
	for _, ns := range scope.Namespaces {
		in = append(in, fmt.Sprintf(ScopeNamespace, ns))
	}
	for _, e := range scope.Entities {
		in = append(in, fmt.Sprintf(ScopeEntity, e))
	}
	return in
}

// ScopeLine is the scope in a run message's form.
func ScopeLine(scope v1alpha1.Scope) string {
	parts := make([]string, 0, len(scope.Namespaces)+len(scope.Entities))
	for _, ns := range scope.Namespaces {
		parts = append(parts, LineNamespace+string(ns))
	}
	for _, e := range scope.Entities {
		parts = append(parts, LineEntity+string(e))
	}
	if len(parts) == 0 {
		return LineNone
	}
	return strings.Join(parts, ", ")
}

const sentencesFile = "internal/roleagent/roleagent.go#"

// ScopeSentenceParts are the parts ScopeSentences renders.
func ScopeSentenceParts() []equipment.Part {
	return []equipment.Part{
		{Name: sentencesFile + "ScopeNamespace", Text: ScopeNamespace},
		{Name: sentencesFile + "ScopeEntity", Text: ScopeEntity},
	}
}

// ScopeLineParts are the parts ScopeLine renders.
func ScopeLineParts() []equipment.Part {
	return []equipment.Part{
		{Name: sentencesFile + "LineNamespace", Text: LineNamespace},
		{Name: sentencesFile + "LineEntity", Text: LineEntity},
		{Name: sentencesFile + "LineNone", Text: LineNone},
	}
}

// ProposeSlot is the one connector slot whose propose tools a role may be
// given (spec 12 §6.4).
const ProposeSlot = "propose"

// ProposeTools are a connector's propose tools a role is given in a slot:
// only from the slot named ProposeSlot and only at Practitioner and above,
// level being the level the role works at. Any other slot or level gets
// none: a write tool never reaches an Apprentice, nor comes through a read
// slot. Sorted. In 0.6.0 only the Mécano binds a propose slot and asks for
// it alone, so the slot check never refuses today: it is kept for the
// roles that come later, whose read slots must not pass a propose tool.
func ProposeTools(c *v1alpha1.TakeCareConnector, level v1alpha1.Level, slot string) []string {
	if slot != ProposeSlot || (level != v1alpha1.LevelPractitioner && level != v1alpha1.LevelExpert) {
		return nil
	}
	var out []string
	for _, tool := range c.Status.Tools {
		if tool.Class == v1alpha1.ToolPropose {
			out = append(out, tool.Name)
		}
	}
	slices.Sort(out)
	return out
}
