// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	networkingv1 "k8s.io/api/networking/v1"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// Inventory is what a sweep reads: names, references and labels, never a
// value read from a Secret or a variable. The controller fills it from its
// cache; the checks only read it.
type Inventory struct {
	// The operator's and the engine's namespaces, always checked.
	OperatorNamespace string
	EngineNamespace   string

	// The platform; nil when there is none.
	Platform *Platform
	// TakeCareRanger main; nil when there is none.
	Ranger *v1alpha1.TakeCareRanger

	// The agents of the namespaces read.
	Agents []Agent
	// The kagent ModelConfigs, by namespace and name.
	ModelConfigs map[NamespacedName]ModelConfig
	// DummyKeySecret names the Secret of the engine's dummy key, the one
	// TakeCare's ModelConfigs name (ADR 0004).
	DummyKeySecret string
	// The TakeCareConnectors, by name.
	Connectors map[string]*v1alpha1.TakeCareConnector
	// The tools each MCP authorization policy the operator rendered
	// admits, by policy name; absent when the policy is not there, nil
	// when its expression is not an allow-list the operator writes.
	AllowLists map[string][]string
	// The NetworkPolicies of the namespaces read.
	NetworkPolicies []networkingv1.NetworkPolicy
	// The target port each Service of the operator's namespace maps a port
	// to, by Service name and port: for the collector's rule (§5.4).
	ServicePorts map[string]map[int32]int32

	// NotRead are the namespaces of the scope the sweep could not read.
	NotRead []string
}

// NamespacedName names a namespaced object.
type NamespacedName struct{ Namespace, Name string }

// Platform is what the checks read of TakeCarePlatform main.
type Platform struct {
	// GatewayURL is the gateway's in-cluster base URL (status.gatewayURL).
	GatewayURL string
	// Gateway names the platform's Gateway, in the operator's namespace.
	Gateway string
	// OTLPEndpoint is spec.observability.otlp.endpoint; empty when unset.
	OTLPEndpoint string
}

// Agent is a kagent Agent or SandboxAgent.
type Agent struct {
	Ref v1alpha1.ObjectReference
	// ModelConfig is the ModelConfig the agent names, in its namespace;
	// kagent's default when it names none.
	ModelConfig string
	// Tools are its MCP servers and the tools it is given on each.
	Tools []AgentTools
	// Role is the TakeCare role whose engine agent it is; nil for a
	// customer's agent.
	Role *Role
	// Pods are the agent's pods, as kagent labels them.
	Pods []Pod
}

// AgentTools are the tools an agent is given on one MCP server.
type AgentTools struct {
	// Server names the kagent RemoteMCPServer.
	Server string
	Names  []string
}

// Role is a TakeCare role, as AGT-04 reads it.
type Role struct {
	Kind      string
	Name      string
	Namespace string
	// Level is the level the role works at (status.level).
	Level    v1alpha1.Level
	ActTools []string
}

// Pod is an agent's pod: its labels and its variables' names. The
// collector drops every value before the pod reaches the inventory.
type Pod struct {
	Name   string
	Labels map[string]string
	Env    []EnvName
	// SecretEnvFrom are the paths of the containers that take variables
	// from a whole Secret (envFrom): their names are not in the pod spec,
	// so AGT-03 cannot read them.
	SecretEnvFrom []string
}

// EnvName is a variable of a container, by name only.
type EnvName struct {
	// Container is the container's path in the pod, by name:
	// spec.containers[kagent], spec.initContainers[setup],
	// spec.ephemeralContainers[debug].
	Container string
	Name      string
	// Secret is the Secret a secretKeyRef takes the value from, by name;
	// empty for any other source.
	Secret string
}

// ModelConfig is what AGT-03 reads of a kagent ModelConfig.
type ModelConfig struct {
	Provider string
	// BaseURL is the provider's endpoint field, and Field its path in the
	// object (spec.openAI.baseUrl…); both empty when the provider has none.
	BaseURL string
	Field   string
	// APIKeySecret names the Secret kagent reads the key from: a name,
	// never its content.
	APIKeySecret string
}
