// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1_test

import (
	"context"
	"strings"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

const wantDisplayName = "displayName must be printable, on one line"

// Concept C21: spec.displayName is optional on every role and on the
// Ranger, at most 32 characters, printable and on one line. Markup is
// accepted here and escaped where a message is rendered.
func TestDisplayNameValidation(t *testing.T) {
	values := []struct {
		name, value, want string
	}{
		{"unset", "", ""},
		{"a nickname", "Rescue One", ""},
		{"accents, a space and an emoji", "Rôdeur du soir 🌙", ""},
		{"Slack markup, escaped at render time", "<!here> & <@U123>", ""},
		{"32 characters", strings.Repeat("é", 32), ""},
		{"33 characters", strings.Repeat("é", 33), wantTooLong},
		{"a newline", "Rescue One\nDoc", wantDisplayName},
		{"a tab", "Rescue One\tDoc", wantDisplayName},
		{"a zero-width space", "Rescue\u200bOne", wantDisplayName},
		{"a right-to-left override", "Rescue One\u202e", wantDisplayName},
		{"a line separator", "Rescue One\u2028Doc", wantDisplayName},
		// A zero-width joiner is a format character: an emoji built with
		// one is refused, as the field's description says.
		{"an emoji built with a zero-width joiner", "Rescue \U0001F468\u200d\U0001F692", wantDisplayName},
		// Letters that show nothing would make a nickname look empty.
		{"a Hangul filler", "\u3164", wantDisplayName},
		{"a Hangul choseong filler", "Rescue\u115fOne", wantDisplayName},
		{"a Hangul jungseong filler", "Rescue\u1160One", wantDisplayName},
		{"a halfwidth Hangul filler", "Rescue\uffa0One", wantDisplayName},
		{"a blank Braille pattern", "\u2800\u2800", wantDisplayName},
		{"a Hangul syllable", "\uad6c\uc870\ub300", ""},
	}
	kinds := []struct {
		name string
		obj  func(v1alpha1.DisplayName) client.Object
	}{
		{"TakeCareDoc", func(v v1alpha1.DisplayName) client.Object { o := docFixture(); o.Spec.DisplayName = v; return o }},
		{"TakeCareIntendant", func(v v1alpha1.DisplayName) client.Object {
			o := intendantFixture()
			o.Spec.DisplayName = v
			return o
		}},
		{"TakeCareKine", func(v v1alpha1.DisplayName) client.Object { o := kineFixture(); o.Spec.DisplayName = v; return o }},
		{"TakeCareMecano", func(v v1alpha1.DisplayName) client.Object { o := mecanoFixture(); o.Spec.DisplayName = v; return o }},
		{"TakeCareRanger", func(v v1alpha1.DisplayName) client.Object { o := ranger("main"); o.Spec.DisplayName = v; return o }},
	}
	for _, k := range kinds {
		for _, v := range values {
			t.Run(k.name+"/"+v.name, func(t *testing.T) {
				obj := k.obj(v1alpha1.DisplayName(v.value))
				err := create(t, obj)
				checkError(t, err, v.want)
				if err != nil {
					return
				}
				// The Ranger is a singleton: delete it now, not at cleanup.
				if err := k8sClient.Delete(context.Background(), obj); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
