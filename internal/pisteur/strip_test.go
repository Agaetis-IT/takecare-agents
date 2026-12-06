// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	corev1 "k8s.io/api/core/v1"
)

// Spec 17 §5.2: no variable's value survives the cache's transform, in any
// kind of container, nor kubectl's last-applied annotation that repeats
// them; the names stay, in their containers, with a secretKeyRef's Secret
// name and nothing else of its source.
func TestStripEnvValues(t *testing.T) {
	const dropped = "value-that-must-not-survive"
	env := func() []corev1.EnvVar {
		return []corev1.EnvVar{
			{Name: envOpenAIKey, Value: dropped},
			{Name: envFromSecret, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				Name: "the-secret", Key: dropped,
			}}},
			{Name: "FROM_FIELD", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: dropped}}},
		}
	}
	p := &corev1.Pod{Annotations: map[string]string{
		"kubectl.kubernetes.io/last-applied-configuration": `{"env":[{"value":"` + dropped + `"}]}`, "kept": "yes",
	}, Spec: corev1.PodSpec{
		InitContainers:      []corev1.Container{{Name: "setup", Env: env()}},
		Containers:          []corev1.Container{{Name: engNS, Env: env()}},
		EphemeralContainers: []corev1.EphemeralContainer{{Name: "debug", Env: env()}},
	}}
	out, err := StripEnvValues(p)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), dropped) || strings.Contains(string(raw), "last-applied") || strings.Contains(string(raw), "fieldRef") {
		t.Errorf("a value survived the transform: %s", raw)
	}
	if out.(*corev1.Pod).Annotations["kept"] != "yes" {
		t.Error("the transform dropped another annotation")
	}
	want := make([]EnvName, 0, 9)
	for _, c := range []string{containerSetup, containerKagent, containerDebug} {
		want = append(want, EnvName{Container: c, Name: envOpenAIKey}, EnvName{Container: c, Name: envFromSecret, Secret: "the-secret"}, EnvName{Container: c, Name: "FROM_FIELD"})
	}
	if diff := cmp.Diff(want, PodEnv(out.(*corev1.Pod))); diff != "" {
		t.Errorf("names (-want +got):\n%s", diff)
	}
	other := &corev1.ConfigMap{Data: map[string]string{"k": "v"}}
	if got, _ := StripEnvValues(other); got != other {
		t.Error("an object that is not a Pod was changed")
	}
}

// envFrom names a whole Secret: the container is listed, whatever comes
// first in its sources; a ConfigMap source alone is not.
func TestPodSecretEnvFrom(t *testing.T) {
	secret := corev1.EnvFromSource{SecretRef: &corev1.SecretEnvSource{Name: "s"}}
	configMap := corev1.EnvFromSource{ConfigMapRef: &corev1.ConfigMapEnvSource{Name: "c"}}
	p := &corev1.Pod{Spec: corev1.PodSpec{
		InitContainers:      []corev1.Container{{Name: "setup", EnvFrom: []corev1.EnvFromSource{configMap}}},
		Containers:          []corev1.Container{{Name: engNS, EnvFrom: []corev1.EnvFromSource{configMap, secret, secret}}},
		EphemeralContainers: []corev1.EphemeralContainer{{Name: "debug", EnvFrom: []corev1.EnvFromSource{secret}}},
	}}
	if diff := cmp.Diff([]string{containerKagent, containerDebug}, PodSecretEnvFrom(p)); diff != "" {
		t.Errorf("containers (-want +got):\n%s", diff)
	}
}
