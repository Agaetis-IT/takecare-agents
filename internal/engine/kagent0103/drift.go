// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package kagent0103

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/internal/apply"
	"github.com/agaetis-it/takecare-agents/internal/engine"
)

// drift is what the engine remembers of one agent whose objects drifted
// from its render: the render (hash), whether the operator applied it
// again since (applied), what the objects held after that apply (seen),
// and the object to name.
type drift struct {
	hash, seen, object string
	applied, refused   bool
}

// hashPattern is the render-hash annotation the operator writes (Hash).
var hashPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

// RenderedHash implements engine.Agents. The Agent is read, and at a's
// own rendering its tool servers listed by the agent's label: no
// ConfigMap is read (the operator may not) and no RemoteMCPServer is read
// by name (it may only list them). The instructions are applied again on
// the held path instead (EnsureInstructions). An Agent held at another
// rendering is only checked for what any render of the operator holds
// (declarative, a hash of its own form): the render that replaces it
// writes the rest.
func (g *Agents) RenderedHash(ctx context.Context, a engine.Agent) (string, error) {
	key := client.ObjectKey{Namespace: a.Namespace, Name: a.Name}
	live := &unstructured.Unstructured{}
	live.SetGroupVersionKind(agentGVK)
	if err := g.Client.Get(ctx, key, live); err != nil {
		if apierrors.IsNotFound(err) {
			// No Agent holds no drift, but a refusal of the render that
			// would write it stays reported (judge).
			return g.judge(key, g.Hash(a), "", "", ""), nil
		}
		return "", fmt.Errorf("get Agent %s: %w", key, err)
	}
	held, hash := live.GetAnnotations()[hashAnnotation], g.Hash(a)
	var servers []unstructured.Unstructured
	object := ""
	if typ, _, _ := unstructured.NestedString(live.Object, "spec", keyType); typ != "Declarative" || !hashPattern.MatchString(held) {
		object = "Agent " + key.String()
	} else if held == hash {
		var err error
		if servers, err = g.servers(ctx, a); err != nil {
			return "", err
		}
		object = drifted(live, servers, a, hash)
	}
	return g.judge(key, hash, held, object, fingerprint(live, servers)), nil
}

// judge decides what RenderedHash returns for a drift (object, "" for
// none): the held hash without one; at the first sight of one, "" so that
// the caller applies the render again; once that apply is done and the
// objects still hold what they held, the render's hash: the drift is
// reported (AgentReadiness), never applied again in a loop. A drift that
// changes is a new one.
//
// A write the operator's own admission policies refused (refused) is
// never the render's hash, which the stored Agent does not prove: the
// held hash at another render (applied again as any render change), none
// at its own (applied again at once, as a drift). So the caller tries the
// write again, once per reconcile: its cause gone, the render lands and
// the refusal is over (applied); staying, it stays reported, and a
// refused write changes nothing that wakes the role.
func (g *Agents) judge(key client.ObjectKey, hash, held, object, seen string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	d := g.drift[key]
	if d != nil && d.hash != hash {
		d = nil
	}
	if d != nil && d.refused {
		if held == hash {
			return ""
		}
		return held
	}
	if object == "" {
		delete(g.drift, key)
		return held
	}
	if d != nil && d.applied && (d.seen == "" || d.seen == seen) {
		d.seen, d.object = seen, object
		return hash
	}
	if g.drift == nil {
		g.drift = map[client.ObjectKey]*drift{}
	}
	g.drift[key] = &drift{hash: hash, object: object}
	return ""
}

// applied records that the render hash of the agent was applied whole: a
// drift seen before it is then judged on what the objects hold after it
// (true: the caller reads them again), and a refusal is over. A refusal
// lifted is judged the same way: a drift another writer holds may have
// outlived it, and the role must not be Ready on it for one reconcile.
func (g *Agents) applied(key client.ObjectKey, hash string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch d := g.drift[key]; {
	case d == nil:
	case d.hash != hash:
		delete(g.drift, key)
	default:
		d.applied, d.refused, d.seen = true, false, ""
		return true
	}
	return false
}

// refused records that the operator's own admission policies refused its
// apply of object: the object holds what the operator does not render.
func (g *Agents) refused(key client.ObjectKey, hash, object string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.drift == nil {
		g.drift = map[client.ObjectKey]*drift{}
	}
	d := g.drift[key]
	if d == nil || d.hash != hash || d.refused && d.object != object {
		d = &drift{hash: hash}
		g.drift[key] = d
	}
	d.object, d.applied, d.refused = object, true, true
}

// ModelRefused records that the operator's own admission policies
// refused the apply of the ModelConfig a's render needs before its Agent
// (roleagent.Apply): the render stops there, and the role reports it
// (AgentReadiness) as a refusal of its own objects.
func (g *Agents) ModelRefused(a engine.Agent, model engine.Model) {
	g.refused(client.ObjectKey{Namespace: a.Namespace, Name: a.Name}, g.Hash(a), "ModelConfig "+model.Namespace+"/"+model.Name)
}

func (g *Agents) forget(key client.ObjectKey) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.drift, key)
}

// drifting is the readiness of an agent whose drift outlived the
// operator's apply, ok false for any other.
func (g *Agents) drifting(namespace, name string) (engine.Readiness, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	d := g.drift[client.ObjectKey{Namespace: namespace, Name: name}]
	if d == nil || !d.applied || d.seen == "" && !d.refused {
		return engine.Readiness{}, false
	}
	why := "differs from what the operator renders after the operator applied it again: another writer holds some of its fields"
	if d.refused {
		why = "holds what the operator does not render, and the operator's admission policies refused its apply"
	}
	return engine.Readiness{Reason: engine.ReasonObjectDrifted, Message: fmt.Sprintf(
		"%s %s; deleting it lets the operator write it again", d.object, why)}, true
}

// write applies obj, one of the agent's objects. A refusal by the
// operator's own admission policies is recorded as a drift of obj and
// ends the apply without an error: the role reports it (AgentReadiness)
// rather than failing at every reconcile.
func (g *Agents) write(ctx context.Context, a engine.Agent, obj client.Object) (bool, error) {
	err := apply.Strict(ctx, g.Client, obj)
	if ownRefusal(err) {
		kind := obj.GetObjectKind().GroupVersionKind().Kind
		g.refused(client.ObjectKey{Namespace: a.Namespace, Name: a.Name}, g.Hash(a), kind+" "+obj.GetNamespace()+"/"+obj.GetName())
		return false, nil
	}
	return err == nil, err
}

// ownRefusal tells a refusal by one of the admission policies that bound
// the operator's own writes (charts/takecare/templates/operator/
// admission.yaml).
func ownRefusal(err error) bool {
	return apierrors.IsForbidden(err) && strings.Contains(err.Error(), "ValidatingAdmissionPolicy 'takecare-operator-")
}

// EnsureInstructions applies the agent's instructions again, a render the
// engine already holds: the operator may not read the ConfigMap, so it
// writes it, which changes nothing stored when it is unchanged.
func (g *Agents) EnsureInstructions(ctx context.Context, a engine.Agent) error {
	_, err := g.write(ctx, a, instructionsConfigMap(a))
	return err
}

// servers lists the agent's tool servers by its label, nil when its name
// is no label value (no server can carry it).
func (g *Agents) servers(ctx context.Context, a engine.Agent) ([]unstructured.Unstructured, error) {
	if len(validation.IsValidLabelValue(a.Name)) > 0 {
		return nil, nil
	}
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(remoteMCPServerGVK.GroupVersion().WithKind("RemoteMCPServerList"))
	if err := g.Client.List(ctx, list, client.InNamespace(a.Namespace), client.MatchingLabels{agentLabel: a.Name}); err != nil {
		return nil, fmt.Errorf("list RemoteMCPServers of %s: %w", a.Name, err)
	}
	return list.Items, nil
}

// drifted names the first of the agent's objects that is not a's render
// at hash, "" when none: the Agent (its render-hash its one annotation,
// its labels, its spec) and every tool server it names, which exists with
// the spec and the labels the operator renders. A server is named after
// its render (serverName) or, for an agent rendered by 0.9.0 and not
// rendered since, <agent>-<connector> (issue #549: no roll at the
// upgrade), accepted under the same check.
func drifted(live *unstructured.Unstructured, servers []unstructured.Unstructured, a engine.Agent, hash string) string {
	agent := "Agent " + a.Namespace + "/" + a.Name
	labels := agentLabels(a)
	if !maps.Equal(live.GetAnnotations(), map[string]string{hashAnnotation: hash}) || !holds(live.GetLabels(), labels) {
		return agent
	}
	named := namedTools(live)
	if len(named) != len(a.Tools) {
		return agent
	}
	byName := map[string]*unstructured.Unstructured{}
	for i := range servers {
		byName[servers[i].GetName()] = &servers[i]
	}
	for i, ts := range a.Tools {
		want := remoteMCPServer(a, ts, labels)
		if named[i] != want.GetName() && named[i] != a.Name+"-"+ts.Connector {
			return agent
		}
		have := byName[named[i]]
		server := "RemoteMCPServer " + a.Namespace + "/" + named[i]
		if have == nil || !sameJSON(have.Object["spec"], want.Object["spec"]) || !holds(have.GetLabels(), want.GetLabels()) ||
			have.GetLabels()[discoveryLabel] != want.GetLabels()[discoveryLabel] {
			return server
		}
	}
	if !sameJSON(live.Object["spec"], renderAgent(a, labels, hash, named).Object["spec"]) {
		return agent
	}
	return ""
}

// namedTools are the names of the tool servers the Agent names, in order.
func namedTools(agent *unstructured.Unstructured) []string {
	tools, _, _ := unstructured.NestedSlice(agent.Object, "spec", "declarative", "tools")
	out := make([]string, 0, len(tools))
	for _, t := range tools {
		item, _ := t.(map[string]any)
		name, _, _ := unstructured.NestedString(item, "mcpServer", keyName)
		out = append(out, name)
	}
	return out
}

// holds says whether have carries every label of want, with its value.
func holds(have, want map[string]string) bool {
	for k, v := range want {
		if x, ok := have[k]; !ok || x != v {
			return false
		}
	}
	return true
}

// sameJSON compares two contents as the API stores them: numbers and
// empty values as JSON reads them back.
func sameJSON(x, y any) bool {
	return reflect.DeepEqual(viaJSON(x), viaJSON(y))
}

func viaJSON(v any) any {
	raw, _ := json.Marshal(v) // unstructured content: cannot fail
	var out any
	_ = json.Unmarshal(raw, &out)
	return out
}

// fingerprint is what the agent's objects hold, their status aside: a
// drift is the same while it is unchanged. Its objects are the Agent and
// the tool servers it names, by name: a list's order is not the API's
// promise, and a server that only carries the agent's label (another
// writer's) is none of them.
func fingerprint(live *unstructured.Unstructured, servers []unstructured.Unstructured) string {
	named := namedTools(live)
	mine := slices.DeleteFunc(slices.Clone(servers), func(s unstructured.Unstructured) bool { return !slices.Contains(named, s.GetName()) })
	slices.SortFunc(mine, func(x, y unstructured.Unstructured) int { return strings.Compare(x.GetName(), y.GetName()) })
	parts := make([]any, 0, 3+3*len(mine))
	parts = append(parts, live.GetLabels(), live.GetAnnotations(), live.Object["spec"])
	for _, s := range mine {
		parts = append(parts, s.GetName(), s.GetLabels(), s.Object["spec"])
	}
	raw, _ := json.Marshal(parts) // unstructured content: cannot fail
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
