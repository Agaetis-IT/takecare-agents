// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package listfile reads, changes and checks the equipment list's file of
// the customer's repository, by convention base-camp/equipment.yaml (spec
// 18 §6.2, §6.3): offline, for the takecare command. A change keeps the
// file's comments; a check runs the CRD's schema and CEL rules, embedded
// at build time, and the operator's own checks.
package listfile

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sync"

	"go.yaml.in/yaml/v3"
	apiextensionsinternal "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/pruning"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/config/crd"
	"github.com/agaetis-it/takecare-agents/internal/equipment"
)

const (
	crdFile    = "takecare.agaetis.fr_takecareequipmentlists.yaml"
	apiVersion = "takecare.agaetis.fr/v1alpha1"
	kind       = "TakeCareEquipmentList"
)

// newFile is a file review creates: the one list, under Audit, the
// default; switching to Enforce is a person's edit (spec 18 §6.2).
const newFile = "apiVersion: " + apiVersion + "\nkind: " + kind + "\nmetadata:\n  name: " + equipment.ListName +
	"\nspec:\n  enforcement: " + string(v1alpha1.EnforcementAudit) + "\n"

// ErrEntryFull refuses an Update whose entry is full: a person frees a
// digest first (spec 18 §6.1).
var ErrEntryFull = errors.New("the entry already holds four digests, all in use: free one in the file first")

// File is the equipment list's file as YAML nodes, its comments kept.
type File struct {
	doc *yaml.Node
}

// Parse reads the file; an empty or absent file is a new list, under
// Audit.
func Parse(raw []byte) (*File, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte(newFile)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse the equipment file: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("the equipment file is not one YAML object")
	}
	return &File{doc: &doc}, nil
}

// Bytes is the file as it would be written.
func (f *File) Bytes() ([]byte, error) {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(f.doc); err != nil {
		return nil, fmt.Errorf("write the equipment file: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("write the equipment file: %w", err)
	}
	return b.Bytes(), nil
}

// field is the value of key in a mapping node, nil when absent.
func field(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// ensure is the value of key in m, created with kind when absent.
func ensure(m *yaml.Node, key string, kind yaml.Kind) *yaml.Node {
	if v := field(m, key); v != nil {
		return v
	}
	v := &yaml.Node{Kind: kind, Tag: map[yaml.Kind]string{yaml.MappingNode: "!!map", yaml.SequenceNode: "!!seq"}[kind]}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
	return v
}

// keys of an entry: its list in the spec, its identifying field, its
// digests field, and the order of a new entry's fields.
type keys struct{ list, id, digests string }

func keysOf(k v1alpha1.EquipmentKind) (keys, []string, error) {
	switch k {
	case v1alpha1.EquipmentKindMcpServer:
		return keys{"mcpServers", "name", "toolsDigests"}, []string{"name", "addon", "url", "toolsDigests", "image"}, nil
	case v1alpha1.EquipmentKindInstructions:
		return keys{"instructions", "role", "digests"}, []string{"role", "digests"}, nil
	}
	return keys{}, nil, fmt.Errorf("unknown equipment kind %q", k)
}

// Apply applies one accepted proposal: an Add appends its entry; an Update
// or a Remove with an entry sets the entry's digests, its other fields and
// their comments left as they are; a Remove without an entry deletes the
// entry. enforcement is never changed (spec 18 §6.2).
func (f *File) Apply(p v1alpha1.EquipmentProposal) error {
	k, order, err := keysOf(p.Kind)
	if err != nil {
		return err
	}
	spec := ensure(f.doc.Content[0], "spec", yaml.MappingNode)
	if spec.Kind != yaml.MappingNode {
		return errors.New("the equipment file's spec is not an object")
	}
	list := field(spec, k.list)
	i := -1
	if list != nil {
		if list.Kind != yaml.SequenceNode {
			return fmt.Errorf("the equipment file's spec.%s is not a list", k.list)
		}
		i = slices.IndexFunc(list.Content, func(n *yaml.Node) bool {
			id := field(n, k.id)
			return n.Kind == yaml.MappingNode && id != nil && id.Value == p.Name
		})
	}
	var entry *yaml.Node
	if p.Entry != "" {
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(p.Entry), &doc); err != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
			return fmt.Errorf("the proposal %s: its entry is not a YAML object", p.ID)
		}
		entry = doc.Content[0]
	}
	switch {
	case p.Action == v1alpha1.ProposalAdd && i >= 0:
		return fmt.Errorf("the proposal %s adds %s %s, which the file lists already", p.ID, p.Kind, p.Name)
	case p.Action == v1alpha1.ProposalAdd && entry == nil:
		return fmt.Errorf("the proposal %s adds no entry", p.ID)
	case p.Action == v1alpha1.ProposalAdd:
		list = ensure(spec, k.list, yaml.SequenceNode)
		list.Content = append(list.Content, ordered(entry, order))
		return nil
	case i < 0:
		return fmt.Errorf("the proposal %s changes %s %s, which the file does not list", p.ID, p.Kind, p.Name)
	case p.Action == v1alpha1.ProposalUpdate && entry == nil:
		return fmt.Errorf("the proposal %s: %w", p.ID, ErrEntryFull)
	case entry == nil:
		list.Content = slices.Delete(list.Content, i, i+1)
		return nil
	}
	digests := field(entry, k.digests)
	if digests == nil || digests.Kind != yaml.SequenceNode {
		return fmt.Errorf("the proposal %s: its entry has no %s", p.ID, k.digests)
	}
	have := ensure(list.Content[i], k.digests, yaml.SequenceNode)
	have.Kind, have.Tag, have.Content = yaml.SequenceNode, "!!seq", digests.Content
	return nil
}

// ordered is a new entry with its fields in the order a person reads them.
func ordered(m *yaml.Node, order []string) *yaml.Node {
	type pair struct{ k, v *yaml.Node }
	var pairs []pair
	for i := 0; i+1 < len(m.Content); i += 2 {
		pairs = append(pairs, pair{m.Content[i], m.Content[i+1]})
	}
	rank := func(k string) int {
		if i := slices.Index(order, k); i >= 0 {
			return i
		}
		return len(order)
	}
	slices.SortStableFunc(pairs, func(a, b pair) int { return cmp.Compare(rank(a.k.Value), rank(b.k.Value)) })
	out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, p := range pairs {
		out.Content = append(out.Content, p.k, p.v)
	}
	return out
}

// Check runs, offline, the checks the API server and the operator run on
// the list: the CRD's schema with no unknown field, its CEL rules, then
// equipment.Validate (spec 18 §6.3). It returns every fault it finds; a
// fault of one stage stops the stages after it.
func Check(ctx context.Context, raw []byte) ([]string, error) {
	s, err := listSchema()
	if err != nil {
		return nil, err
	}
	var obj map[string]any
	if err := sigsyaml.UnmarshalStrict(raw, &obj); err != nil {
		return []string{"the file does not parse: " + err.Error()}, nil
	}
	if obj == nil {
		return []string{"the file is empty"}, nil
	}
	if obj["apiVersion"] != apiVersion || obj["kind"] != kind {
		return []string{fmt.Sprintf("the file is not a %s of %s", kind, apiVersion)}, nil
	}
	var faults []string
	for _, e := range validation.ValidateCustomResource(nil, obj, s.validator) {
		faults = append(faults, e.Error())
	}
	dup := map[string]any{}
	if err := sigsyaml.Unmarshal(raw, &dup); err != nil {
		return nil, fmt.Errorf("read the file again: %w", err)
	}
	for _, f := range pruning.PruneWithOptions(dup, s.structural, true, structuralschema.UnknownFieldPathOptions{TrackUnknownFieldPaths: true}) {
		faults = append(faults, fmt.Sprintf("unknown field %q", f))
	}
	if len(faults) > 0 {
		return faults, nil
	}
	if v := cel.NewValidator(s.structural, true, celconfig.PerCallLimit); v != nil {
		errs, _ := v.Validate(ctx, nil, s.structural, obj, nil, celconfig.RuntimeCELCostBudget)
		for _, e := range errs {
			faults = append(faults, e.Error())
		}
	}
	if len(faults) > 0 {
		return faults, nil
	}
	var l v1alpha1.TakeCareEquipmentList
	if err := sigsyaml.UnmarshalStrict(raw, &l); err != nil {
		return []string{"the file does not decode: " + err.Error()}, nil
	}
	if err := equipment.Validate(&l); err != nil {
		return []string{err.Error()}, nil
	}
	return nil, nil
}

type schema struct {
	validator  validation.SchemaValidator
	structural *structuralschema.Structural
}

// listSchema reads the embedded CRD of the list once: its served version.
var listSchema = sync.OnceValues(func() (schema, error) {
	raw, err := fs.ReadFile(crd.FS, crdFile)
	if err != nil {
		return schema{}, fmt.Errorf("the embedded CRD %s: %w", crdFile, err)
	}
	var def apiextensionsv1.CustomResourceDefinition
	if err := sigsyaml.UnmarshalStrict(raw, &def); err != nil {
		return schema{}, fmt.Errorf("the embedded CRD %s: %w", crdFile, err)
	}
	for _, v := range def.Spec.Versions {
		if v.Name != "v1alpha1" || v.Schema == nil || v.Schema.OpenAPIV3Schema == nil {
			continue
		}
		var internal apiextensionsinternal.JSONSchemaProps
		if err := apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(v.Schema.OpenAPIV3Schema, &internal, nil); err != nil {
			return schema{}, fmt.Errorf("the embedded CRD %s: %w", crdFile, err)
		}
		validator, _, err := validation.NewSchemaValidator(&internal)
		if err != nil {
			return schema{}, fmt.Errorf("the embedded CRD %s: %w", crdFile, err)
		}
		structural, err := structuralschema.NewStructural(&internal)
		if err != nil {
			return schema{}, fmt.Errorf("the embedded CRD %s: %w", crdFile, err)
		}
		return schema{validator: validator, structural: structural}, nil
	}
	return schema{}, fmt.Errorf("the embedded CRD %s serves no v1alpha1", crdFile)
})
