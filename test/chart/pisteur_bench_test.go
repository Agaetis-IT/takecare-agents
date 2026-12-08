// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package chart

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/pruning"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/yaml"
)

// The Pisteur bench's objects (spec 17 §13: test/pisteur, its fixtures, its
// Pisteurs and its Doc) are ones the pinned CRDs admit, kagent's included,
// with no field they do not know: the bench runs on a cluster in CI only,
// and a fixture the API server refuses, or one whose misspelled field it
// drops, would be found there twenty minutes later, or never.
func TestPisteurBenchObjectsAgainstTheCRDs(t *testing.T) {
	type crdSchema struct {
		validator validation.SchemaCreateValidator
		structure *structuralschema.Structural
	}
	schemas := map[schema.GroupVersionKind]crdSchema{}
	for _, o := range ofKind(render(t, crdsChart, flagSet, "demo.enabled=true"), "CustomResourceDefinition") {
		var crd apiextensionsv1.CustomResourceDefinition
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &crd); err != nil {
			t.Fatal(err)
		}
		for _, v := range crd.Spec.Versions {
			if v.Schema == nil || v.Schema.OpenAPIV3Schema == nil {
				continue
			}
			var internal apiextensions.JSONSchemaProps
			if err := apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(v.Schema.OpenAPIV3Schema, &internal, nil); err != nil {
				t.Fatal(err)
			}
			validator, _, err := validation.NewSchemaValidator(&internal)
			if err != nil {
				t.Fatal(err)
			}
			structure, err := structuralschema.NewStructural(&internal)
			if err != nil {
				t.Fatal(err)
			}
			schemas[schema.GroupVersionKind{Group: crd.Spec.Group, Version: v.Name, Kind: crd.Spec.Names.Kind}] = crdSchema{validator, structure}
		}
	}

	root := filepath.Join(repoRoot, "test", "pisteur")
	checked := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".yaml") {
			return err
		}
		raw, err := os.ReadFile(path) //nolint:gosec // the repository's own files
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		dec := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(raw), 4096)
		for {
			var u unstructured.Unstructured
			if err := dec.Decode(&u.Object); errors.Is(err, io.EOF) {
				return nil
			} else if err != nil {
				return err
			}
			// Values, expectations and healthy.yaml are not objects.
			if u.Object == nil || u.GetKind() == "" || u.GetAPIVersion() == "" {
				continue
			}
			gvk := u.GroupVersionKind()
			s, ok := schemas[gvk]
			if !ok {
				// A kind of Kubernetes' own, which no CRD describes.
				if strings.HasSuffix(gvk.Group, "kagent.dev") || strings.HasSuffix(gvk.Group, "agaetis.fr") {
					t.Errorf("%s: %s %s: no CRD of the charts serves %s", rel, gvk.Kind, u.GetName(), gvk)
				}
				continue
			}
			checked++
			for _, e := range validation.ValidateCustomResource(nil, u.Object, s.validator) {
				t.Errorf("%s: %s %s: %v", rel, gvk.Kind, u.GetName(), e)
			}
			dropped := pruning.PruneWithOptions(u.DeepCopy().Object, s.structure, true, structuralschema.UnknownFieldPathOptions{TrackUnknownFieldPaths: true})
			if len(dropped) > 0 {
				t.Errorf("%s: %s %s: fields the CRD does not know, which the API server would drop: %v", rel, gvk.Kind, u.GetName(), dropped)
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	// The fixtures' agents and connectors, the two Pisteurs and the Doc.
	if checked < 15 {
		t.Errorf("only %d custom resources checked under test/pisteur: the walk misses the fixtures", checked)
	}
}
