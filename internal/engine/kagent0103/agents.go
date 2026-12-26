// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kagent0103

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/internal/engine"
)

var (
	agentGVK           = schema.GroupVersionKind{Group: kagentGroup, Version: kagentVersion, Kind: "Agent"}
	remoteMCPServerGVK = schema.GroupVersionKind{Group: kagentGroup, Version: kagentVersion, Kind: "RemoteMCPServer"}
	sandboxAgentGVK    = schema.GroupVersionKind{Group: kagentGroup, Version: kagentVersion, Kind: "SandboxAgent"}
)

// Field names that recur in the rendered objects.
const (
	keyName        = "name"
	keyType        = "type"
	keyDescription = "description"
)

// Names and values kagent 0.10.7 and the chart agree on.
const (
	// agentLabel marks every object of one agent, for pruning and deletion.
	agentLabel = "takecare.agaetis.fr/agent"
	// hashAnnotation records the rendering the Agent holds.
	hashAnnotation = "takecare.agaetis.fr/render-hash"
	// instructionsKey is the ConfigMap key of the system message.
	instructionsKey = "instructions.md"
	// controllerService and controllerPort serve A2A in the engine
	// namespace (chart value kagent.fullnameOverride: kagent).
	controllerService = "kagent-controller"
	controllerPort    = 8083
	// mcpTimeout bounds one tool call of the agent.
	mcpTimeout = "30s"
	// discoveryLabel set to discoveryDisabled on a RemoteMCPServer stops
	// the controller's tool discovery (kagent v0.10.7).
	discoveryLabel    = "kagent.dev/discovery"
	discoveryDisabled = "disabled"
)

// ErrEmptyAllowList refuses a tool server without tools. On kagent 0.10.7 an
// empty toolNames gives the agent every tool of the server, read in the
// sources pinned by ADR 0007:
//
//  1. kagent v0.10.7, go/core/internal/controller/translator/agent/adk_api_translator.go,
//     translateRemoteMCPServerTarget: toolNames is copied into the agent's
//     config as "tools", a field marked omitempty (go/api/adk/types.go);
//  2. kagent v0.10.7, python/packages/kagent-adk/src/kagent/adk/types.py:
//     "tools" defaults to an empty list and is passed as tool_filter to the
//     MCP toolset;
//  3. google-adk 1.38.0 (pinned by kagent's uv.lock),
//     src/google/adk/tools/base_toolset.py, BaseToolset._is_tool_selected:
//     "if not self.tool_filter: return True".
//
// An absence must never be a permission: a server with no allowed tool is
// not given to the agent, and the gateway's policy refuses it anyway.
var ErrEmptyAllowList = errors.New("a tool server without an allow-list would expose every tool of the server")

// +kubebuilder:rbac:groups=kagent.dev,resources=agents,verbs=get;list;watch;create;patch;delete,namespace=kagent
// +kubebuilder:rbac:groups=kagent.dev,resources=remotemcpservers,verbs=list;watch;create;patch;delete,namespace=kagent
// +kubebuilder:rbac:groups="",resources=configmaps,verbs=create;patch;delete,namespace=kagent
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get,namespace=kagent

// Agents provisions kagent Agents, their RemoteMCPServers and the ConfigMap
// of their instructions.
type Agents struct {
	Client client.Client
	// Live reads the agents' Deployments from the API server, never from a
	// cache (AgentCurrent, ADR 0041), and the Agents and SandboxAgents
	// that name a stale tool server (namedServers). The operator always sets it; only
	// tests leave it nil, which reads through Client: a cached Client
	// would start an informer on Deployments, which needs list and watch,
	// rights the operator's Role does not grant.
	Live client.Reader

	// mu guards drift: the agents whose objects drifted from their
	// render, by the Agent's key (RenderedHash). A role's controller and
	// its runs share one Agents, so that both see the drift.
	mu    sync.Mutex
	drift map[client.ObjectKey]*drift
}

var _ engine.Agents = (*Agents)(nil)

// Engine is the kagent 0.10.7 implementation of the whole boundary.
type Engine struct {
	Models
	Agents
	Runs
}

var _ engine.Engine = (*Engine)(nil)

// AgentTypes implements engine.Agents. The instructions' ConfigMaps are
// written by server-side apply and deleted, never read or watched.
func (*Agents) AgentTypes() []schema.GroupVersionKind {
	return []schema.GroupVersionKind{agentGVK, remoteMCPServerGVK}
}

// Endpoint implements engine.Agents: kagent serves every agent's A2A on its
// controller, at /api/a2a/<namespace>/<agent>.
//
// What the controller serves below that path, read in kagent v0.10.7
// (checked on a cluster at 0.10.3; these files are unchanged since):
// go/core/internal/httpserver/server.go routes the
// prefix /api/a2a/{namespace}/{name} to the A2A mux, which picks the
// agent's handler by namespace and name (a2a_handler_mux.go, ServeHTTP).
// That handler (SetAgentHandler) serves the agent card when the path ends
// with /.well-known/agent-card.json and passes every other path to the
// agent's A2A JSON-RPC endpoint, whatever the rest of the path: an
// invented sub-path is the agent's own endpoint (a GET answers JSON-RPC
// -32600, invalid request). Nothing else lives below an agent's path on
// 0.10.7; the smoke pins that answer so that a version that serves more
// there is noticed.
func (*Agents) Endpoint(namespace, name string) engine.Endpoint {
	return engine.Endpoint{
		Host: fmt.Sprintf("%s.%s.svc.cluster.local", controllerService, namespace),
		Port: controllerPort,
		Path: fmt.Sprintf("/api/a2a/%s/%s", namespace, name),
	}
}

// Hash implements engine.Agents.
func (*Agents) Hash(a engine.Agent) string {
	raw, _ := json.Marshal(a) // plain data: cannot fail
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// EnsureAgent implements engine.Agents, in the order that rolls the agent
// once (issue #549). kagent 0.10.7 reconciles an Agent, and rolls its
// Deployment when the compiled configuration changes, on every change of
// a RemoteMCPServer the Agent names (go/core/internal/controller/
// agent_controller.go, SetupWithManager; watch_helpers.go,
// addCommonAgentWatches). A tool server is named after its own render
// (serverName), so a changed server is a new object no Agent names yet:
// writing it starts nothing. The Agent then switches to the new servers in
// one write, and the servers no Agent names any more go last (prune). A
// failure between two steps leaves the Agent on servers that exist, and
// the next call, or PruneServers once the render is held, finishes.
func (g *Agents) EnsureAgent(ctx context.Context, a engine.Agent) error {
	for _, ts := range a.Tools {
		if len(ts.Tools) == 0 {
			return fmt.Errorf("agent %s, connector %s: %w", a.Name, ts.Connector, ErrEmptyAllowList)
		}
	}
	labels := agentLabels(a)
	keep := map[string]bool{}
	names := make([]string, 0, len(a.Tools))
	objects := make([]client.Object, 0, len(a.Tools)+2)
	for _, ts := range a.Tools {
		server := remoteMCPServer(a, ts, labels)
		keep[server.GetName()] = true
		names = append(names, server.GetName())
		objects = append(objects, server)
	}
	objects = append(objects, instructionsConfigMap(a), renderAgent(a, labels, g.Hash(a), names))
	for _, obj := range objects {
		// A write the operator's own policies refuse stops the render:
		// the role reports the object (AgentReadiness).
		if ok, err := g.write(ctx, a, obj); !ok {
			return err
		}
	}
	if g.applied(client.ObjectKey{Namespace: a.Namespace, Name: a.Name}, g.Hash(a)) {
		// The render applied again over a drift: what the objects hold
		// now says at once whether the drift outlived it, so that the
		// role reports it at this reconcile.
		if _, err := g.RenderedHash(ctx, a); err != nil {
			return err
		}
	}
	return g.prune(ctx, a.Namespace, a.Name, keep, false)
}

// instructionsConfigMap is the ConfigMap of the agent's instructions, the
// one render of it (EnsureAgent, EnsureInstructions).
func instructionsConfigMap(a engine.Agent) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		APIVersion: "v1", Kind: "ConfigMap",
		Name: instructionsName(a.Name), Namespace: a.Namespace, Labels: agentLabels(a),
		Data: map[string]string{instructionsKey: a.Instructions},
	}
}

// PruneServers removes the tool servers of the agent's earlier renders
// that no Agent names any more: EnsureAgent's last step, for a render the
// engine already holds. A prune that failed, or that kept a server an
// Agent read from a cache that had not seen the switch still named, ends
// here at a later reconcile. An agent rendered by 0.9.0 keeps its
// <agent>-<connector> servers, which its own Agent names, until its next
// render change: nothing is deleted, and one Get of that Agent is the
// only read beyond its servers' list.
func (g *Agents) PruneServers(ctx context.Context, a engine.Agent) error {
	labels := agentLabels(a)
	keep := map[string]bool{}
	for _, ts := range a.Tools {
		keep[remoteMCPServer(a, ts, labels).GetName()] = true
	}
	return g.prune(ctx, a.Namespace, a.Name, keep, false)
}

// agentLabels are the labels of every object of the agent.
func agentLabels(a engine.Agent) map[string]string {
	labels := map[string]string{agentLabel: a.Name}
	maps.Copy(labels, a.Labels)
	return labels
}

// serverHashLen is the length of the hash in a tool server's name: 64
// bits. Two servers share a name only if a name's hash, computed over
// the other's agent and connector, falls inside it: a preimage of 64 bits.
const serverHashLen = 16

// maxConnectorPart bounds the connector's part of a tool server's name:
// the API's bound on a connector exposed to agents
// (v1alpha1.MaxConnectorName, which a test holds it to).
const maxConnectorPart = 63

// serverName names a tool server after its own render:
// <agent>-<hash>-<connector>, the hash over the agent's name, the
// connector and the server's spec. The same server gets the same name at
// every render, so nothing changes at rest, and a render that leaves a
// server's spec as it is (the instructions, the model, the allow-list,
// which lives on the Agent) keeps its name. A role's agent name is at
// most 63 characters, and the connector's part too: a connector stored
// past that bound (a report connector given another type since) is cut
// to it, the hash, over its whole name, keeping the name its own. The
// name is at most 144, within the 253 of an object's name. It starts with
// <agent>-, as the chart's admission policy on the operator's Agents
// requires of every tool server they name.
func serverName(agent, connector string, spec map[string]any) string {
	raw, _ := json.Marshal([]any{agent, connector, spec}) // plain data: cannot fail
	sum := sha256.Sum256(raw)
	suffix := connector
	if len(suffix) > maxConnectorPart {
		suffix = strings.TrimRight(suffix[:maxConnectorPart], "-.")
	}
	return agent + "-" + hex.EncodeToString(sum[:])[:serverHashLen] + "-" + suffix
}

// remoteMCPServer is the one place a tool server is rendered: options such
// as a bound on the size of tool results (issue #13) go here.
func remoteMCPServer(a engine.Agent, ts engine.ToolServer, labels map[string]string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(remoteMCPServerGVK)
	obj.SetNamespace(a.Namespace)
	if a.Sidecar != nil {
		// kagent's controller cannot reach the pod's loopback: its tool
		// discovery is off, the server stays Accepted with the reason
		// DiscoveryDisabled and the agent resolves its tools at run time
		// (kagent v0.10.7, go/core/pkg/consts/labels.go; ADR 0030).
		with := maps.Clone(labels)
		with[discoveryLabel] = discoveryDisabled
		labels = with
	}
	obj.SetLabels(labels)
	spec := map[string]any{
		keyDescription:     fmt.Sprintf("%s connector, through the gateway route of %s", ts.Connector, a.Name),
		"protocol":         "STREAMABLE_HTTP",
		"url":              ts.URL,
		"timeout":          mcpTimeout,
		"terminateOnClose": true,
	}
	obj.Object["spec"] = spec
	obj.SetName(serverName(a.Name, ts.Connector, spec))
	return obj
}

// renderAgent follows the manifest validated by spike 001 (report §13):
// runtime python, the only one whose model calls join the trace on 0.10.
// servers names the tool server of each of a.Tools, in order.
func renderAgent(a engine.Agent, labels map[string]string, hash string, servers []string) *unstructured.Unstructured {
	tools := make([]any, 0, len(a.Tools))
	for i, ts := range a.Tools {
		tools = append(tools, map[string]any{
			keyType: "McpServer",
			"mcpServer": map[string]any{
				"apiGroup":       kagentGroup,
				"kind":           "RemoteMCPServer",
				keyName:          servers[i],
				"toolNames":      toAny(ts.Tools),
				"allowedHeaders": []any{"traceparent", "x-conversation-id"},
			},
		})
	}
	// kagent's controller does not forward these to agent pods: they are set
	// per Agent (report §5.3). The python runtime captures content unless
	// told otherwise.
	capture := "false"
	if a.CaptureContent {
		capture = "true"
	}
	deployment := map[string]any{
		"env": []any{
			map[string]any{keyName: "ADK_CAPTURE_MESSAGE_CONTENT_IN_SPANS", "value": capture},
			map[string]any{keyName: "TRACELOOP_TRACE_CONTENT", "value": capture},
		},
		"resources": map[string]any{
			"requests": map[string]any{"cpu": "50m", "memory": "128Mi"},
			"limits":   map[string]any{"memory": "512Mi"},
		},
	}
	if a.Sidecar != nil {
		// SharedDeploymentSpec (kagent v0.10.7): volumes are added to the
		// pod, extraContainers run beside the agent's container, which
		// mounts none of them (its volumeMounts are left unset).
		volumes := make([]any, 0, len(a.Sidecar.Volumes))
		for i := range a.Sidecar.Volumes {
			volumes = append(volumes, toMap(&a.Sidecar.Volumes[i]))
		}
		deployment["volumes"] = volumes
		deployment["extraContainers"] = []any{toMap(&a.Sidecar.Container)}
	}
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(agentGVK)
	obj.SetName(a.Name)
	obj.SetNamespace(a.Namespace)
	obj.SetLabels(labels)
	obj.SetAnnotations(map[string]string{hashAnnotation: hash})
	obj.Object["spec"] = map[string]any{
		keyType:        "Declarative",
		keyDescription: a.Description,
		"declarative": map[string]any{
			"runtime":     "python",
			"modelConfig": a.Model,
			"stream":      false,
			"systemMessageFrom": map[string]any{
				keyType: "ConfigMap", keyName: instructionsName(a.Name), "key": instructionsKey,
			},
			"tools": tools,
			"a2aConfig": map[string]any{"skills": []any{map[string]any{
				"id": a.Skill.ID, keyName: a.Skill.ID, keyDescription: a.Skill.Description,
				"tags": toAny(a.Skill.Tags), "inputModes": []any{"text"}, "outputModes": []any{"text"},
			}}},
			"deployment": deployment,
		},
	}
	return obj
}

// toMap is a Kubernetes core type as unstructured content, its fields
// named as the API names them.
func toMap(obj any) map[string]any {
	m, _ := runtime.DefaultUnstructuredConverter.ToUnstructured(obj) // a core type: cannot fail
	return m
}

func instructionsName(agent string) string { return agent + "-instructions" }

func toAny(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

// prune deletes the agent's tool servers that are no longer rendered
// (keep) and that no Agent or SandboxAgent of the namespace names: one
// still named, as read, waits for a later call. The agent's own Agent is
// read first: when it names every stale server, as it does for an agent
// rendered by 0.9.0 until its next render change, nothing is deleted and
// the namespace's agents are not listed. With deleting, the agent itself
// is gone, and every tool server of it goes. A server of it is one that
// carries the agent's label and is named <agent>-…: the label alone, which
// whoever writes in the namespace can set, never gets a server deleted.
func (g *Agents) prune(ctx context.Context, namespace, name string, keep map[string]bool, deleting bool) error {
	if len(validation.IsValidLabelValue(name)) > 0 {
		// No tool server carries a label the API server refuses, so none
		// is to prune; the selector itself would be refused, and the
		// role's deletion would fail at every attempt.
		return nil
	}
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(remoteMCPServerGVK.GroupVersion().WithKind("RemoteMCPServerList"))
	if err := g.Client.List(ctx, list, client.InNamespace(namespace), client.MatchingLabels{agentLabel: name}); err != nil {
		return fmt.Errorf("list RemoteMCPServers of %s: %w", name, err)
	}
	named := map[string]bool{}
	if !deleting {
		var err error
		if named, err = g.namedServers(ctx, namespace, name, list.Items, keep); err != nil {
			return err
		}
	}
	for i := range list.Items {
		if keep[list.Items[i].GetName()] || named[list.Items[i].GetName()] {
			continue
		}
		// Every server the operator renders for the agent is named
		// <agent>-… (serverName, and 0.9.0's <agent>-<connector>): one
		// that only carries the label is not one of them, and stays.
		if !strings.HasPrefix(list.Items[i].GetName(), name+"-") {
			continue
		}
		if err := g.Client.Delete(ctx, &list.Items[i]); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete RemoteMCPServer %s: %w", list.Items[i].GetName(), err)
		}
	}
	return nil
}

// namedServers are the stale servers (those of servers not in keep) that
// an Agent or a SandboxAgent of the namespace names, read live. None
// stale: nothing is read. The agent's own Agent is read first, with one
// Get; the namespace's Agents and SandboxAgents are listed only when it
// leaves a stale server unnamed, that is once a render switched it to
// new servers. Both kinds are read: a person's agent may name a role's
// server, and kagent watches its servers for both. A cluster without the
// SandboxAgent CRD has none; without the Agent CRD the read fails.
func (g *Agents) namedServers(ctx context.Context, namespace, name string, servers []unstructured.Unstructured, keep map[string]bool) (map[string]bool, error) {
	named := map[string]bool{}
	unnamed := func() bool {
		return slices.ContainsFunc(servers, func(s unstructured.Unstructured) bool { return !keep[s.GetName()] && !named[s.GetName()] })
	}
	if !unnamed() {
		return named, nil
	}
	// Read live, as rollout does: the invariant then holds whatever the
	// Client caches, unstructured objects included.
	var live client.Reader = g.Client
	if g.Live != nil {
		live = g.Live
	}
	own := &unstructured.Unstructured{}
	own.SetGroupVersionKind(agentGVK)
	switch err := live.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, own); {
	case err == nil:
		addNamed(named, own, namespace)
		if !unnamed() {
			return named, nil
		}
	case !apierrors.IsNotFound(err):
		return nil, fmt.Errorf("get Agent %s/%s: %w", namespace, name, err)
	}
	for _, gvk := range []schema.GroupVersionKind{agentGVK, sandboxAgentGVK} {
		agents := &unstructured.UnstructuredList{}
		agents.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
		switch err := live.List(ctx, agents, client.InNamespace(namespace)); {
		case gvk == sandboxAgentGVK && meta.IsNoMatchError(err):
			// A kagent installed without the SandboxAgent CRD: none can
			// name a server (the Pisteur skips that kind the same way).
			continue
		case err != nil:
			return nil, fmt.Errorf("list %ss of %s: %w", gvk.Kind, namespace, err)
		}
		for i := range agents.Items {
			addNamed(named, &agents.Items[i], namespace)
		}
	}
	return named, nil
}

// addNamed adds the RemoteMCPServers of the namespace an Agent or a
// SandboxAgent names among its tools (v1alpha2 McpServerTool: apiGroup
// kagent.dev or empty, kind RemoteMCPServer, the agent's namespace unless
// it names one).
func addNamed(named map[string]bool, agent *unstructured.Unstructured, namespace string) {
	tools, _, _ := unstructured.NestedSlice(agent.Object, "spec", "declarative", "tools")
	for _, t := range tools {
		item, _ := t.(map[string]any)
		ref, _ := item["mcpServer"].(map[string]any)
		group, _ := ref["apiGroup"].(string)
		kind, _ := ref["kind"].(string)
		ns, _ := ref["namespace"].(string)
		server, _ := ref[keyName].(string)
		if (group == kagentGroup || group == "") && kind == remoteMCPServerGVK.Kind && (ns == "" || ns == namespace) {
			named[server] = true
		}
	}
}

// AgentReadiness implements engine.Agents: kagent sets Accepted once it
// translated the Agent and Ready once its Deployment is available. Ready
// comes before the pod serves A2A (report §3): the caller checks the card.
func (g *Agents) AgentReadiness(ctx context.Context, namespace, name string) (engine.Readiness, error) {
	obj, r, err := g.agent(ctx, namespace, name)
	if obj == nil {
		return r, err
	}
	return readiness(obj, namespace, name), nil
}

// AgentCurrent is AgentReadiness for the agent's latest rendering: kagent
// must also have reconciled the Agent's current generation
// (status.observedGeneration, v1alpha2 AgentStatus in kagent 0.10.7).
// Until it has, Accepted and Ready describe the previous rendering: its
// Ready only says that the Deployment has an available replica
// (AvailableReplicas > 0), which an old pod still being replaced is. So
// the agent's Deployment must also have finished its rollout (rollout).
func (g *Agents) AgentCurrent(ctx context.Context, namespace, name string) (engine.Readiness, error) {
	obj, r, err := g.agent(ctx, namespace, name)
	if obj == nil {
		return r, err
	}
	observed, _, _ := unstructured.NestedInt64(obj.Object, "status", "observedGeneration")
	if gen := obj.GetGeneration(); observed != gen {
		return engine.Readiness{Reason: "AgentGenerationPending", Message: fmt.Sprintf(
			"Agent %s/%s: the engine has reconciled generation %d, not the current %d", namespace, name, observed, gen)}, nil
	}
	if r := readiness(obj, namespace, name); !r.Ready {
		return r, nil
	}
	return g.rollout(ctx, obj)
}

// reasonAgentMissing is the readiness reason of an agent without Agent.
const reasonAgentMissing = "AgentMissing"

// agent reads the Agent; nil with the readiness to report when one of
// the agent's objects drifted from its render (RenderedHash) or the Agent
// does not exist, or with the error.
func (g *Agents) agent(ctx context.Context, namespace, name string) (*unstructured.Unstructured, engine.Readiness, error) {
	if r, ok := g.drifting(namespace, name); ok {
		return nil, r, nil
	}
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(agentGVK)
	if err := g.Client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, obj); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, engine.Readiness{Reason: reasonAgentMissing, Message: fmt.Sprintf("Agent %s/%s does not exist", namespace, name)}, nil
		}
		return nil, engine.Readiness{}, fmt.Errorf("get Agent %s/%s: %w", namespace, name, err)
	}
	return obj, engine.Readiness{}, nil
}

// readiness reads kagent's Accepted and Ready conditions on the Agent.
func readiness(obj *unstructured.Unstructured, namespace, name string) engine.Readiness {
	conditions, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	for _, want := range []string{conditionAccepted, "Ready"} {
		idx := slices.IndexFunc(conditions, func(c any) bool {
			m, ok := c.(map[string]any)
			return ok && m[keyType] == want
		})
		if idx < 0 {
			return engine.Readiness{Reason: "Agent" + want + "Pending", Message: fmt.Sprintf("Agent %s/%s has no %s condition yet", namespace, name, want)}
		}
		cond, _ := conditions[idx].(map[string]any)
		if cond["status"] != "True" {
			reason, _ := cond["reason"].(string)
			message, _ := cond["message"].(string)
			return engine.Readiness{Reason: "Agent" + want + "False", Message: fmt.Sprintf("Agent %s/%s: %s: %s", namespace, name, reason, message)}
		}
	}
	return engine.Readiness{Ready: true, Reason: "AgentReady", Message: fmt.Sprintf("Agent %s/%s is accepted and ready", namespace, name)}
}

// DeleteAgent implements engine.Agents.
func (g *Agents) DeleteAgent(ctx context.Context, namespace, name string) error {
	g.forget(client.ObjectKey{Namespace: namespace, Name: name})
	agent := &unstructured.Unstructured{}
	agent.SetGroupVersionKind(agentGVK)
	agent.SetName(name)
	agent.SetNamespace(namespace)
	if err := g.Client.Delete(ctx, agent); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("delete Agent %s/%s: %w", namespace, name, err)
	}
	if err := g.prune(ctx, namespace, name, nil, true); err != nil {
		return err
	}
	cm := &corev1.ConfigMap{Name: instructionsName(name), Namespace: namespace}
	err := g.Client.Delete(ctx, cm)
	if notOurs(err) {
		// A ConfigMap of that name without the agent label is someone
		// else's: the policy on the operator's writes keeps it, and the
		// deletion of the agent goes on without it.
		return nil
	}
	if client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("delete ConfigMap %s/%s: %w", namespace, cm.Name, err)
	}
	return nil
}

// configMapsPolicy is the admission policy that bounds the operator's
// ConfigMaps (charts/takecare/templates/operator/admission.yaml).
const configMapsPolicy = "takecare-operator-configmaps"

// notOurs tells a refusal by configMapsPolicy: the ConfigMap is not one
// the operator wrote. The operator has no right to read the engine
// namespace's ConfigMaps, so the refusal is how it learns it.
func notOurs(err error) bool {
	return apierrors.IsForbidden(err) && strings.Contains(err.Error(), "ValidatingAdmissionPolicy '"+configMapsPolicy+"'")
}
