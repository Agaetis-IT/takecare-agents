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

// PodEnv lists a Pod's variables by name, each with its container's path,
// ephemeral containers included.
func PodEnv(p *corev1.Pod) []EnvName {
	var out []EnvName
	add := func(path, name string, env []corev1.EnvVar) {
		for _, e := range env {
			out = append(out, EnvName{Container: path + "[" + name + "]", Name: e.Name})
		}
	}
	for _, c := range p.Spec.InitContainers {
		add("spec.initContainers", c.Name, c.Env)
	}
	for _, c := range p.Spec.Containers {
		add("spec.containers", c.Name, c.Env)
	}
	for _, c := range p.Spec.EphemeralContainers {
		add("spec.ephemeralContainers", c.Name, c.Env)
	}
	return out
}

// PodSecretEnvFrom lists the paths of a Pod's containers that take
// variables from a whole Secret (envFrom): the variables' names live in the
// Secret, which the Pisteur never reads.
func PodSecretEnvFrom(p *corev1.Pod) []string {
	var out []string
	add := func(path, name string, from []corev1.EnvFromSource) {
		for _, f := range from {
			if f.SecretRef != nil {
				out = append(out, path+"["+name+"]")
				return
			}
		}
	}
	for _, c := range p.Spec.InitContainers {
		add("spec.initContainers", c.Name, c.EnvFrom)
	}
	for _, c := range p.Spec.Containers {
		add("spec.containers", c.Name, c.EnvFrom)
	}
	for _, c := range p.Spec.EphemeralContainers {
		add("spec.ephemeralContainers", c.Name, c.EnvFrom)
	}
	return out
}
