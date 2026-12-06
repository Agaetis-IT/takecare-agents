// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	corev1 "k8s.io/api/core/v1"
)

// lastApplied is the annotation kubectl apply writes: the whole object as
// applied, variables' values included.
const lastApplied = "kubectl.kubernetes.io/last-applied-configuration"

// StripEnvValues is the operator cache's transform for Pods (spec 17
// §5.2): it keeps each variable's name and drops its value and valueFrom
// as the Pod is decoded, before anything is kept, compared, hashed or
// logged. Of valueFrom it keeps only a secretKeyRef's Secret name, a name
// and not a value, so that AGT-03 can tell the engine's dummy key apart. It
// drops kubectl's last-applied annotation, which repeats the values.
// Anything that is not a Pod passes unchanged.
func StripEnvValues(obj any) (any, error) {
	p, ok := obj.(*corev1.Pod)
	if !ok {
		return obj, nil
	}
	delete(p.Annotations, lastApplied)
	strip := func(env []corev1.EnvVar) {
		for i := range env {
			var from *corev1.EnvVarSource
			if r := env[i].ValueFrom; r != nil && r.SecretKeyRef != nil && r.SecretKeyRef.Name != "" {
				from = &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{Name: r.SecretKeyRef.Name}}
			}
			env[i].Value, env[i].ValueFrom = "", from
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

// PodEnv lists a Pod's variables by name, each with its container's path
// and the Secret it is taken from, ephemeral containers included.
func PodEnv(p *corev1.Pod) []EnvName {
	var out []EnvName
	add := func(path, name string, env []corev1.EnvVar) {
		for _, e := range env {
			v := EnvName{Container: path + "[" + name + "]", Name: e.Name}
			if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
				v.Secret = e.ValueFrom.SecretKeyRef.Name
			}
			out = append(out, v)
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

// NewPod is what the checks read of a Pod: its name, labels, ServiceAccount,
// images and variables' names.
func NewPod(p *corev1.Pod) Pod {
	out := Pod{
		Name: p.Name, Namespace: p.Namespace, Labels: p.Labels, ServiceAccount: p.Spec.ServiceAccountName,
		Env: PodEnv(p), SecretEnvFrom: PodSecretEnvFrom(p),
	}
	for _, c := range p.Spec.InitContainers {
		out.Images = append(out.Images, Image{Container: "spec.initContainers[" + c.Name + "]", Image: c.Image})
	}
	for _, c := range p.Spec.Containers {
		out.Images = append(out.Images, Image{Container: "spec.containers[" + c.Name + "]", Image: c.Image})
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
