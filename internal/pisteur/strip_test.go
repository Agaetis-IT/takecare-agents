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
// kind of container; the names stay, in their containers.
func TestStripEnvValues(t *testing.T) {
	const dropped = "value-that-must-not-survive"
	env := func() []corev1.EnvVar {
		return []corev1.EnvVar{
			{Name: envOpenAIKey, Value: dropped},
			{Name: envFromSecret, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				Name: dropped, Key: dropped,
			}}},
		}
	}
	p := &corev1.Pod{Spec: corev1.PodSpec{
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
	if strings.Contains(string(raw), dropped) || strings.Contains(string(raw), "valueFrom") {
		t.Errorf("a value survived the transform: %s", raw)
	}
	want := []EnvName{
		{Container: containerSetup, Name: envOpenAIKey}, {Container: containerSetup, Name: envFromSecret},
		{Container: containerKagent, Name: envOpenAIKey}, {Container: containerKagent, Name: envFromSecret},
		{Container: containerDebug, Name: envOpenAIKey}, {Container: containerDebug, Name: envFromSecret},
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
