// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	corev1 "k8s.io/api/core/v1"
)

// StripEnvValues is the operator cache's transform for Pods (spec 17
// §5.2): it keeps each variable's name and drops its value and valueFrom
// as the Pod is decoded, before anything is kept, compared, hashed or
// logged. Anything that is not a Pod passes unchanged.
func StripEnvValues(obj any) (any, error) {
	p, ok := obj.(*corev1.Pod)
	if !ok {
		return obj, nil
	}
	strip := func(env []corev1.EnvVar) {
		for i := range env {
			env[i].Value, env[i].ValueFrom = "", nil
		}
	}
	for i := range p.Spec.InitContainers {
		strip(p.Spec.InitContainers[i].Env)
	}
	for i := range p.Spec.Containers {
		strip(p.Spec.Containers[i].Env)
	}
	for i := range p.Spec.EphemeralContainers {
		strip(p.Spec.EphemeralContainers[i].Env)
	}
	return p, nil
}

// PodEnv lists a Pod's variables by name, each with its container's path.
func PodEnv(p *corev1.Pod) []EnvName {
	var out []EnvName
	add := func(path string, cs []corev1.Container) {
		for _, c := range cs {
			for _, e := range c.Env {
				out = append(out, EnvName{Container: path + "[" + c.Name + "]", Name: e.Name})
			}
		}
	}
	add("spec.initContainers", p.Spec.InitContainers)
	add("spec.containers", p.Spec.Containers)
	return out
}
