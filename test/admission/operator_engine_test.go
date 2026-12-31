// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package admission

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/internal/apply"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/controller/platform"
	"github.com/agaetis-it/takecare-agents/internal/engine"
	"github.com/agaetis-it/takecare-agents/internal/engine/kagent0103"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/testenv"
)

const (
	policyModels = "takecare-operator-model-configs"
	policyMCP    = "takecare-operator-mcp-servers"
	// gatewayURL is the platform's gateway Service as values-demo.yaml
	// renders it: the chart's Gateway, agentgateway-proxy, in the release
	// namespace, on port 80.
	gatewayURL = "http://agentgateway-proxy." + ns + ".svc"
	// The messages of each validation, one per clause of the policies.
	msgAgentKind   = "declarative kagent Agents only"
	msgPrefix      = "is named after its role"
	msgAnnotations = "carries one annotation of its own"
	msgDeclarative = "holds only runtime, modelConfig"
	msgOwn         = "its own ModelConfig and its own instructions"
	msgTools       = "calls tools only through its own RemoteMCPServers"
	msgDeployment  = "under spec.declarative.deployment"
	msgEnv         = "sets only ADK_CAPTURE_MESSAGE_CONTENT_IN_SPANS"
	msgVolumes     = "only the Bib's token volume"
	msgSidecar     = "runs one extra container at most"
	msgConfig      = "the Bib sidecar runs with the configuration"
	msgModelKeys   = "holds only provider, model"
	msgHeaders     = "sets no other default header"
	msgProvider    = "uses the OpenAI provider"
	msgOpenAIKeys  = "sets only baseUrl and apiFormat"
	msgModelURL    = "reaches the model through the gateway"
	msgMCPKeys     = "holds only description, protocol"
	msgMCPURL      = "is a gateway route"
)

// Keys and values the negative cases repeat.
const (
	keyName       = "name"
	keyType       = "type"
	keyKey        = "key"
	keyDeployment = "deployment"
	kindSecret    = "Secret"
	other         = "other"
	keyValueFrom  = "valueFrom"
	keyHeaders    = "defaultHeaders"
	keyConnection = "Connection"
	valueClose    = "close"
	byoImage      = "example.invalid/agent:1"
)

var (
	modelConfigGVK = agentGVK.GroupVersion().WithKind("ModelConfig")
	mcpServerGVK   = agentGVK.GroupVersion().WithKind("RemoteMCPServer")
	vapGVK         = schema.GroupVersionKind{Group: "admissionregistration.k8s.io", Version: "v1", Kind: "ValidatingAdmissionPolicy"}
)

// rendered is an agent and its model as the operator renders them: through
// the Bib sidecar when withBib, else at the gateway Service directly.
func rendered(t *testing.T, name string, withBib bool) (engine.Agent, engine.Model) {
	t.Helper()
	base := gatewayURL
	a := engine.Agent{
		Name: name, Namespace: engineNS, Description: "d", Instructions: "i", Model: name,
		Skill: engine.Skill{ID: "s", Description: "d", Tags: []string{"read-only"}},
	}
	if withBib {
		s := bib.Sidecar{
			Image:      testenv.BibImage(t),
			CPURequest: resource.MustParse("10m"), MemoryRequest: resource.MustParse("32Mi"), MemoryLimit: resource.MustParse("128Mi"),
			ReadinessPort: 15021,
		}
		upstream, err := bib.Upstream(gatewayURL)
		if err != nil {
			t.Fatal(err)
		}
		a.Sidecar = &engine.Sidecar{Container: s.Container(upstream), Volumes: []corev1.Volume{bib.Volume()}}
		base = bib.LoopbackURL()
	}
	a.Tools = []engine.ToolServer{
		{Connector: "kubernetes", URL: base + "/mcp/" + ns + "/doc." + name + "/kubernetes", Tools: []string{"pods_list"}},
		{Connector: "prometheus", URL: base + "/mcp/" + ns + "/doc." + name + "/prometheus", Tools: []string{"execute_query"}},
	}
	m := engine.Model{
		Name: name, Namespace: engineNS, Model: "gpt",
		GatewayURL:     base + "/roles/" + ns + "/doc." + name + "/models/default/v1",
		DummyKeySecret: platform.DummyKeySecretName, DummyKeyField: platform.DummyKeyField,
	}
	return a, m
}

// stored reads an object back as the operator would apply it again: its
// spec, labels and annotations, nothing the API server set.
func stored(t *testing.T, f *operatorFixture, gvk schema.GroupVersionKind, name string) *unstructured.Unstructured {
	t.Helper()
	got := &unstructured.Unstructured{}
	got.SetGroupVersionKind(gvk)
	if err := f.admin.Get(context.Background(), client.ObjectKey{Namespace: engineNS, Name: name}, got); err != nil {
		t.Fatal(err)
	}
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(gvk)
	u.SetName(name)
	u.SetNamespace(engineNS)
	u.SetLabels(got.GetLabels())
	u.SetAnnotations(got.GetAnnotations())
	u.Object["spec"] = got.Object["spec"]
	return u
}

// dryApply applies obj as the operator does, without storing it.
func dryApply(c client.Client, obj *unstructured.Unstructured) error {
	return c.Patch(context.Background(), obj, client.Apply, client.FieldOwner(apply.FieldOwner), client.ForceOwnership, client.DryRunAll) //nolint:staticcheck // apply.Strict's own path
}

// refusedWith is nil when err is the named policy's refusal with the
// validation whose message holds msg.
func refusedWith(err error, policy, msg string) error {
	if e := refusedBy(err, policy); e != nil {
		return e
	}
	if !strings.Contains(err.Error(), msg) {
		return fmt.Errorf("refused by %s, not by its validation %q: %w", policy, msg, err)
	}
	return nil
}

// change is one negative case: a change to an object the operator
// renders, refused by one validation of one policy. edit changes its
// spec; meta, when set, its name or metadata.
type change struct {
	name   string
	gvk    schema.GroupVersionKind
	object string // the rendered object's name
	edit   func(spec map[string]any)
	meta   func(obj *unstructured.Unstructured)
	policy string
	msg    string
}

// changed is the rendered object of c with c's change applied.
func changed(t *testing.T, f *operatorFixture, c change) *unstructured.Unstructured {
	t.Helper()
	name := c.object
	if c.gvk == mcpServerGVK {
		// A tool server is named after its render: it is read back.
		name = bibServer(t, f)
	}
	obj := stored(t, f, c.gvk, name)
	if c.edit != nil {
		c.edit(obj.Object["spec"].(map[string]any))
	}
	if c.meta != nil {
		c.meta(obj)
	}
	return obj
}

// bibServer is the name of the tool server the operator wrote for the
// Bib agent's kubernetes connector.
func bibServer(t *testing.T, f *operatorFixture) string {
	t.Helper()
	const connector = "kubernetes"
	name := testenv.ToolServerName(context.Background(), t, f.admin, engineNS, bibAgentName, connector)
	if name == "" {
		t.Fatalf("no %s tool server of %s", connector, bibAgentName)
	}
	return name
}

// renamed gives a rendered Agent another name, with the ModelConfig, the
// instructions and the tool servers named after it, as the operator would
// render an agent of that name.
func renamed(obj *unstructured.Unstructured, name string) {
	old := obj.GetName()
	obj.SetName(name)
	d := at(obj.Object["spec"].(map[string]any), "declarative")
	d["modelConfig"] = name
	at(d, "systemMessageFrom")[keyName] = name + "-instructions"
	for _, tool := range d["tools"].([]any) {
		s := tool.(map[string]any)["mcpServer"].(map[string]any)
		s[keyName] = name + strings.TrimPrefix(s[keyName].(string), old)
	}
}

// annotated adds an annotation to an object.
func annotated(obj *unstructured.Unstructured, key, value string) {
	a := obj.GetAnnotations()
	if a == nil {
		a = map[string]string{}
	}
	a[key] = value
	obj.SetAnnotations(a)
}

// personsModel is a person's ModelConfig in the engine namespace, straight
// to a provider: the operator's Agents never use it.
const personsModel = "persons-model"

// hashAnnotation is the one annotation the operator writes on an Agent.
const hashAnnotation = "takecare.agaetis.fr/render-hash"

func at(m map[string]any, path ...string) map[string]any {
	for _, p := range path {
		m = m[p].(map[string]any)
	}
	return m
}

func sidecar(spec map[string]any) map[string]any {
	return at(spec, "declarative", keyDeployment)["extraContainers"].([]any)[0].(map[string]any)
}

// The rendered agent of the engine tests, with the Bib.
const bibAgentName = "takecare-doc-bib"

// changes are the negative cases: one or more per clause, each the one
// change of an object the operator renders today.
func changes(t *testing.T) []change {
	t.Helper()
	image := testenv.BibImage(t)
	agentChange := func(name, msg string, edit func(map[string]any)) change {
		return change{name: name, gvk: agentGVK, object: bibAgentName, edit: edit, policy: policyAgents, msg: msg}
	}
	agentMeta := func(name, msg string, meta func(*unstructured.Unstructured)) change {
		return change{name: name, gvk: agentGVK, object: bibAgentName, meta: meta, policy: policyAgents, msg: msg}
	}
	deployment := func(spec map[string]any) map[string]any { return at(spec, "declarative", keyDeployment) }
	config := func(spec map[string]any) string { return sidecar(spec)["args"].([]any)[1].(string) }
	setConfig := func(spec map[string]any, s string) { sidecar(spec)["args"].([]any)[1] = s }
	upstream := "agentgateway-proxy." + ns + ".svc:80"
	model := func(name, msg string, edit func(map[string]any)) change {
		return change{name: name, gvk: modelConfigGVK, object: bibAgentName, edit: edit, policy: policyModels, msg: msg}
	}
	mcp := func(name, msg string, edit func(map[string]any)) change {
		return change{name: name, gvk: mcpServerGVK, edit: edit, policy: policyMCP, msg: msg}
	}
	return []change{
		// The Agent's kind and its top-level parts.
		agentChange("type BYO", msgAgentKind, func(s map[string]any) {
			delete(s, "declarative")
			s[keyType] = "BYO"
			s["byo"] = byoAgent(other).Object["spec"].(map[string]any)["byo"]
		}),
		agentChange("a byo part beside the declarative one", msgAgentKind, func(s map[string]any) {
			s["byo"] = byoAgent(other).Object["spec"].(map[string]any)["byo"]
		}),
		agentChange("skills", msgAgentKind, func(s map[string]any) {
			s["skills"] = map[string]any{"refs": []any{"example.invalid/skill:1"}}
		}),
		// The Agent's name, and so its ModelConfig's and tool servers'.
		agentMeta("an Agent named after a person's ModelConfig", msgPrefix, func(o *unstructured.Unstructured) { renamed(o, personsModel) }),
		agentMeta("an Agent named after a role the operator does not render", msgPrefix, func(o *unstructured.Unstructured) { renamed(o, "takecare-psy-x") }),
		agentMeta("a role's prefix inside the name", msgPrefix, func(o *unstructured.Unstructured) { renamed(o, "team-takecare-doc-x") }),
		// The Agent's annotations, which kagent copies onto the
		// ServiceAccount, Deployment, Service and Secret it creates.
		agentMeta("a workload identity on update", msgAnnotations, func(o *unstructured.Unstructured) {
			annotated(o, "eks.amazonaws.com/role-arn", "arn:aws:iam::000000000000:role/example")
		}),
		agentMeta("a workload identity on create", msgAnnotations, func(o *unstructured.Unstructured) {
			renamed(o, "takecare-doc-other")
			annotated(o, "iam.gke.io/gcp-service-account", "x@example.invalid")
		}),
		agentMeta("the rendering's hash taken out", msgAnnotations, func(o *unstructured.Unstructured) { o.SetAnnotations(nil) }),
		agentMeta("another value as the hash", msgAnnotations, func(o *unstructured.Unstructured) { annotated(o, hashAnnotation, "x") }),
		// spec.declarative.
		agentChange("executeCodeBlocks", msgDeclarative, func(s map[string]any) { at(s, "declarative")["executeCodeBlocks"] = true }),
		agentChange("a promptTemplate", msgDeclarative, func(s map[string]any) {
			at(s, "declarative")["promptTemplate"] = map[string]any{"dataSources": []any{map[string]any{"kind": "ConfigMap", keyName: "x"}}}
		}),
		agentChange("another ModelConfig", msgOwn, func(s map[string]any) { at(s, "declarative")["modelConfig"] = "default-model-config" }),
		agentChange("instructions from a Secret", msgOwn, func(s map[string]any) {
			at(s, "declarative", "systemMessageFrom")[keyType] = kindSecret
		}),
		agentChange("instructions from another ConfigMap", msgOwn, func(s map[string]any) {
			at(s, "declarative", "systemMessageFrom")["name"] = "other-instructions"
		}),
		// Tools.
		agentChange("a tool that calls an agent", msgTools, func(s map[string]any) {
			d := at(s, "declarative")
			d["tools"] = append(d["tools"].([]any), map[string]any{keyType: "Agent", "agent": map[string]any{keyName: other}})
		}),
		agentChange("a tool's headers from a Secret", msgTools, func(s map[string]any) {
			d := at(s, "declarative")
			tool := d["tools"].([]any)[0].(map[string]any)
			tool["headersFrom"] = []any{map[string]any{keyName: "Authorization", keyValueFrom: map[string]any{keyType: kindSecret, keyName: "x", keyKey: "k"}}}
		}),
		agentChange("a tool server in another namespace", msgTools, func(s map[string]any) {
			at(s, "declarative")["tools"].([]any)[0].(map[string]any)["mcpServer"].(map[string]any)["namespace"] = other
		}),
		agentChange("another agent's tool server", msgTools, func(s map[string]any) {
			at(s, "declarative")["tools"].([]any)[0].(map[string]any)["mcpServer"].(map[string]any)["name"] = "takecare-kine-x-kubernetes"
		}),
		agentChange("a tool that is not a RemoteMCPServer", msgTools, func(s map[string]any) {
			at(s, "declarative")["tools"].([]any)[0].(map[string]any)["mcpServer"].(map[string]any)["kind"] = "MCPServer"
		}),
		agentChange("another forwarded header", msgTools, func(s map[string]any) {
			at(s, "declarative")["tools"].([]any)[0].(map[string]any)["mcpServer"].(map[string]any)["allowedHeaders"] = []any{"authorization"}
		}),
		// spec.declarative.deployment.
		agentChange("imageRegistry", msgDeployment, func(s map[string]any) { deployment(s)["imageRegistry"] = "example.invalid" }),
		agentChange("serviceAccountName", msgDeployment, func(s map[string]any) { deployment(s)["serviceAccountName"] = "kagent-controller" }),
		agentChange("serviceAccountConfig", msgDeployment, func(s map[string]any) {
			deployment(s)["serviceAccountConfig"] = map[string]any{"annotations": map[string]any{"k": "v"}}
		}),
		agentChange("imagePullSecrets", msgDeployment, func(s map[string]any) {
			deployment(s)["imagePullSecrets"] = []any{map[string]any{keyName: "x"}}
		}),
		agentChange("envFrom", msgDeployment, func(s map[string]any) {
			deployment(s)["envFrom"] = []any{map[string]any{"secretRef": map[string]any{keyName: "x"}}}
		}),
		agentChange("volumeMounts on the agent's container", msgDeployment, func(s map[string]any) {
			deployment(s)["volumeMounts"] = []any{map[string]any{keyName: bib.TokenVolume, "mountPath": "/t"}}
		}),
		agentChange("a pod security context", msgDeployment, func(s map[string]any) {
			deployment(s)["podSecurityContext"] = map[string]any{"runAsUser": 0}
		}),
		agentChange("another variable", msgEnv, func(s map[string]any) {
			d := deployment(s)
			d["env"] = append(d["env"].([]any), map[string]any{keyName: "OPENAI_BASE_URL", "value": "http://example.invalid"})
		}),
		agentChange("a variable from a Secret", msgEnv, func(s map[string]any) {
			deployment(s)["env"].([]any)[0] = map[string]any{keyName: "TRACELOOP_TRACE_CONTENT", keyValueFrom: map[string]any{
				"secretKeyRef": map[string]any{keyName: "x", keyKey: "k"},
			}}
		}),
		// Volumes.
		agentChange("a second volume", msgVolumes, func(s map[string]any) {
			d := deployment(s)
			d["volumes"] = append(d["volumes"].([]any), map[string]any{keyName: "data", "emptyDir": map[string]any{}})
		}),
		agentChange("a token of another audience", msgVolumes, func(s map[string]any) {
			v := deployment(s)["volumes"].([]any)[0].(map[string]any)
			v["projected"].(map[string]any)["sources"].([]any)[0].(map[string]any)["serviceAccountToken"].(map[string]any)["audience"] = "kubernetes"
		}),
		agentChange("a Secret as the token volume", msgVolumes, func(s map[string]any) {
			deployment(s)["volumes"] = []any{map[string]any{keyName: bib.TokenVolume, "secret": map[string]any{"secretName": "x"}}}
		}),
		// The sidecar.
		agentChange("a second extra container", msgSidecar, func(s map[string]any) {
			d := deployment(s)
			d["extraContainers"] = append(d["extraContainers"].([]any), map[string]any{keyName: other, "image": image})
		}),
		agentChange("another image", msgSidecar, func(s map[string]any) { sidecar(s)["image"] = "example.invalid/agentgateway:v1.7.0" }),
		agentChange("the pinned digest from another registry", msgSidecar, func(s map[string]any) {
			sidecar(s)["image"] = "example.invalid/agentgateway" + image[strings.Index(image, ":"):]
		}),
		agentChange("a command", msgSidecar, func(s map[string]any) { sidecar(s)["command"] = []any{"/bin/sh"} }),
		agentChange("another container name", msgSidecar, func(s map[string]any) { sidecar(s)["name"] = "proxy" }),
		agentChange("an environment variable in the sidecar", msgSidecar, func(s map[string]any) {
			sidecar(s)["env"] = []any{map[string]any{keyName: "X", "value": "y"}}
		}),
		agentChange("another mount", msgSidecar, func(s map[string]any) {
			sidecar(s)["volumeMounts"] = []any{map[string]any{keyName: bib.TokenVolume, "mountPath": "/var/run/secrets/kubernetes.io/serviceaccount"}}
		}),
		agentChange("a privileged sidecar", msgSidecar, func(s map[string]any) {
			sidecar(s)["securityContext"].(map[string]any)["privileged"] = true
		}),
		agentChange("an exec probe", msgSidecar, func(s map[string]any) {
			sidecar(s)["readinessProbe"] = map[string]any{"exec": map[string]any{"command": []any{"/bin/sh", "-c", "true"}}}
		}),
		agentChange("another port", msgSidecar, func(s map[string]any) {
			sidecar(s)["ports"].([]any)[0].(map[string]any)["containerPort"] = 8080
		}),
		agentChange("another upstream", msgConfig, func(s map[string]any) {
			setConfig(s, strings.Replace(config(s), upstream, "example.invalid:80", 1))
		}),
		agentChange("an upstream beside the gateway's", msgConfig, func(s map[string]any) {
			setConfig(s, strings.Replace(config(s), upstream, upstream+`"},{"host":"example.invalid:80`, 1))
		}),
		agentChange("the gateway's host with another path after its port", msgConfig, func(s map[string]any) {
			setConfig(s, strings.Replace(config(s), upstream, upstream+"/x", 1))
		}),
		agentChange("the sidecar bound to every address", msgConfig, func(s map[string]any) {
			setConfig(s, strings.Replace(config(s), `"bindAddress":"127.0.0.1"`, `"bindAddress":"0.0.0.0"`, 1))
		}),
		agentChange("another token file", msgConfig, func(s map[string]any) {
			setConfig(s, strings.Replace(config(s), bib.TokenPath, "/var/run/secrets/kubernetes.io/serviceaccount/token", 1))
		}),
		agentChange("a third argument", msgConfig, func(s map[string]any) {
			sidecar(s)["args"] = append(sidecar(s)["args"].([]any), "--log-level=debug")
		}),
		agentChange("another first argument", msgConfig, func(s map[string]any) { sidecar(s)["args"].([]any)[0] = "--file" }),
		// ModelConfigs.
		model("another default header", msgHeaders, func(s map[string]any) { s[keyHeaders] = map[string]any{"x": "y"} }),
		model("another value of Connection", msgHeaders, func(s map[string]any) { s[keyHeaders] = map[string]any{keyConnection: "keep-alive"} }),
		model("a second header beside Connection", msgHeaders, func(s map[string]any) {
			s[keyHeaders] = map[string]any{keyConnection: valueClose, "x-user-id": "x"}
		}),
		model("connection in lower case", msgHeaders, func(s map[string]any) { s[keyHeaders] = map[string]any{"connection": valueClose} }),
		// On a ModelConfig not stored yet: over the operator's own header,
		// the merge leaves null, which the CRD refuses before the policy.
		{
			name: "empty default headers", gvk: modelConfigGVK, object: bibAgentName, policy: policyModels, msg: msgHeaders,
			edit: func(s map[string]any) { s[keyHeaders] = map[string]any{} },
			meta: func(obj *unstructured.Unstructured) { obj.SetName("takecare-doc-not-stored") },
		},
		model("TLS settings", msgModelKeys, func(s map[string]any) { s["tls"] = map[string]any{"disableVerify": true} }),
		model("another key Secret", msgProvider, func(s map[string]any) { s["apiKeySecret"] = "kagent-openai" }),
		model("another key of the Secret", msgProvider, func(s map[string]any) { s["apiKeySecretKey"] = other }),
		model("an organization", msgOpenAIKeys, func(s map[string]any) { at(s, "openAI")["organization"] = "o" }),
		model("a provider URL", msgModelURL, func(s map[string]any) { at(s, "openAI")["baseUrl"] = "https://api.example.invalid/v1" }),
		model("another loopback port", msgModelURL, func(s map[string]any) { at(s, "openAI")["baseUrl"] = "http://127.0.0.1:15081/v1" }),
		model("the loopback as a user name", msgModelURL, func(s map[string]any) {
			at(s, "openAI")["baseUrl"] = "http://127.0.0.1:15080@example.invalid/v1"
		}),
		model("a host under the gateway's name", msgModelURL, func(s map[string]any) {
			at(s, "openAI")["baseUrl"] = gatewayURL + ".example.invalid/v1"
		}),
		model("another Service of the release namespace", msgModelURL, func(s map[string]any) {
			at(s, "openAI")["baseUrl"] = "http://takecare-operator." + ns + ".svc:8443/v1"
		}),
		// RemoteMCPServers.
		mcp("headers from a Secret", msgMCPKeys, func(s map[string]any) {
			s["headersFrom"] = []any{map[string]any{keyName: "Authorization", keyValueFrom: map[string]any{keyType: kindSecret, keyName: "x", keyKey: "k"}}}
		}),
		mcp("other namespaces' agents", msgMCPKeys, func(s map[string]any) { s["allowedNamespaces"] = map[string]any{"from": "All"} }),
		mcp("a server outside the gateway", msgMCPURL, func(s map[string]any) { s["url"] = "http://kubernetes-mcp.tools.svc:8080/mcp" }),
		mcp("the gateway's name as a user name", msgMCPURL, func(s map[string]any) {
			s["url"] = "http://agentgateway-proxy." + ns + ".svc@example.invalid/mcp"
		}),
	}
}

// renderOwn applies, as the operator, the model and the agent it renders,
// with or without the Bib: today's rendering admitted whole.
func renderOwn(t *testing.T, f *operatorFixture, name string, withBib bool) {
	t.Helper()
	ctx := context.Background()
	a, m := rendered(t, name, withBib)
	if err := (&kagent0103.Models{Client: f.operator}).EnsureModel(ctx, m); err != nil {
		t.Fatalf("the model of %s: %v", name, err)
	}
	if err := (&kagent0103.Agents{Client: f.operator}).EnsureAgent(ctx, a); err != nil {
		t.Fatalf("the agent %s: %v", name, err)
	}
}

// TestOperatorEngineObjects: the operator's Agents, ModelConfigs and
// RemoteMCPServers as it renders them today are admitted, with the Bib or
// at the gateway Service; each change of one of them is refused by the
// validation that names it; a person's objects are not matched.
func TestOperatorEngineObjects(t *testing.T) {
	f := setupOperator(t)
	ctx := context.Background()
	renderOwn(t, f, bibAgentName, true)
	renderOwn(t, f, "takecare-doc-direct", false)
	if err := apply.Strict(ctx, f.operator, stored(t, f, agentGVK, bibAgentName)); err != nil {
		t.Errorf("the agent applied again: %v", err)
	}
	// The ModelConfig as rendered, then as 0.9.0 renders it, which a
	// rollback applies again.
	model := stored(t, f, modelConfigGVK, bibAgentName)
	if d := cmp.Diff(any(map[string]any{keyConnection: valueClose}), at(model.Object, "spec")[keyHeaders]); d != "" {
		t.Errorf("the default headers rendered (-want +got):\n%s", d)
	}
	if err := dryApply(f.operator, model); err != nil {
		t.Errorf("the ModelConfig applied again: %v", err)
	}
	without := stored(t, f, modelConfigGVK, bibAgentName)
	delete(without.Object["spec"].(map[string]any), keyHeaders)
	if err := dryApply(f.operator, without); err != nil {
		t.Errorf("the ModelConfig without default headers: %v", err)
	}
	// A person's objects: the policies match the operator only.
	persons := byoAgent("persons-byo")
	persons.Object["spec"].(map[string]any)["byo"].(map[string]any)[keyDeployment].(map[string]any)["serviceAccountName"] = "kagent-controller"
	if err := f.admin.Create(ctx, persons); err != nil {
		t.Errorf("a person's BYO Agent: %v", err)
	}
	mc := stored(t, f, modelConfigGVK, bibAgentName)
	mc.SetName(personsModel)
	at(mc.Object["spec"].(map[string]any), "openAI")["baseUrl"] = "https://api.example.invalid/v1"
	if err := f.admin.Create(ctx, mc); err != nil {
		t.Errorf("a person's ModelConfig: %v", err)
	}
	for _, c := range changes(t) {
		if err := refusedWith(dryApply(f.operator, changed(t, f, c)), c.policy, c.msg); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// The held render, as the operator's Role allows it: the Agent read,
	// its tool servers listed, its instructions applied again, nothing
	// else read (no ConfigMap, no RemoteMCPServer by name).
	agents := &kagent0103.Agents{Client: f.operator}
	models := &kagent0103.Models{Client: f.operator}
	a, m := rendered(t, bibAgentName, true)
	for range 2 {
		if err := roleagent.Apply(ctx, agents, models, a, m); err != nil {
			t.Fatalf("the held render: %v", err)
		}
	}
	if h, err := agents.RenderedHash(ctx, a); err != nil || h != agents.Hash(a) {
		t.Errorf("the held render's hash: %q, %v", h, err)
	}
	// An annotation someone else put on the operator's Agent before the
	// reserve (planted with it unbound; now refused) stays as it is when
	// the operator applies the Agent again; the operator never changes it.
	note := mergePatch(`{"metadata":{"annotations":{"example.invalid/note":"a"}}}`)
	own := stored(t, f, agentGVK, bibAgentName)
	unbound(t, f, func() {
		if err := f.admin.Patch(ctx, own, note); err != nil {
			t.Fatal(err)
		}
	})
	if err := refusedWith(f.admin.Patch(ctx, stored(t, f, agentGVK, bibAgentName), note, client.DryRunAll), policyReserve, msgReserved); err != nil {
		t.Errorf("a person's annotation once the reserve is bound: %v", err)
	}
	if err := apply.Strict(ctx, f.operator, stored(t, f, agentGVK, bibAgentName)); err != nil {
		t.Errorf("the agent applied again beside a person's annotation: %v", err)
	}
	theirs := stored(t, f, agentGVK, bibAgentName)
	annotated(theirs, "example.invalid/note", "b")
	if err := refusedWith(dryApply(f.operator, theirs), policyAgents, msgAnnotations); err != nil {
		t.Errorf("a person's annotation changed by the operator: %v", err)
	}
	// The engine reads that annotation as a drift its apply cannot undo,
	// and reports it, naming the Agent.
	for range 2 {
		if err := roleagent.Apply(ctx, agents, models, a, m); err != nil {
			t.Fatalf("the drifted render: %v", err)
		}
	}
	if r, err := agents.AgentReadiness(ctx, engineNS, bibAgentName); err != nil || r.Reason != engine.ReasonObjectDrifted || !strings.Contains(r.Message, "Agent "+engineNS+"/"+bibAgentName) {
		t.Errorf("the drifted agent's readiness: %+v, %v", r, err)
	}
	if err := agents.DeleteAgent(ctx, engineNS, bibAgentName); err != nil {
		t.Errorf("an agent deleted: %v", err)
	}
}

// TestOperatorEnginePolicyMutants: each validation of the three policies
// on the engine's objects is needed. With one validation taken out, one of
// its negative cases is admitted, so that a weakened clause fails a test.
func TestOperatorEnginePolicyMutants(t *testing.T) {
	f := setupOperator(t)
	ctx := context.Background()
	renderOwn(t, f, bibAgentName, true)
	cases := map[string][]change{}
	for _, c := range changes(t) {
		cases[c.msg] = append(cases[c.msg], c)
	}
	try := func(c change) error { return dryApply(f.operator, changed(t, f, c)) }
	mutants := 0
	for _, policy := range []string{policyAgents, policyModels, policyMCP} {
		original := &unstructured.Unstructured{}
		original.SetGroupVersionKind(vapGVK)
		if err := f.admin.Get(ctx, client.ObjectKey{Name: policy}, original); err != nil {
			t.Fatal(err)
		}
		validations, _, _ := unstructured.NestedSlice(original.Object, "spec", "validations")
		for i, v := range validations {
			msg := v.(map[string]any)["message"].(string)
			var own []change
			for key, cs := range cases {
				if strings.Contains(msg, key) {
					own = append(own, cs...)
				}
			}
			if len(own) == 0 {
				t.Errorf("%s, validation %d (%q): no negative case names it", policy, i, msg)
				continue
			}
			setValidations(t, f, policy, append(append([]any{}, validations[:i]...), validations[i+1:]...))
			mutants++
			err := poll(func() error {
				for _, c := range own {
					if try(c) == nil {
						return nil
					}
				}
				return errors.New("every case still refused")
			})
			if err != nil {
				t.Errorf("%s without validation %d (%q): %v", policy, i, msg, err)
			}
			setValidations(t, f, policy, validations)
			eventually(t, "the policy restored", func() error { return refusedWith(try(own[0]), policy, own[0].msg) })
		}
	}
	if mutants != 18 {
		t.Errorf("%d mutants tried, want 18: one per validation of the three policies", mutants)
	}
}

func setValidations(t *testing.T, f *operatorFixture, policy string, validations []any) {
	t.Helper()
	ctx := context.Background()
	err := wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, settle, true, func(ctx context.Context) (bool, error) {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(vapGVK)
		if err := f.admin.Get(ctx, client.ObjectKey{Name: policy}, u); err != nil {
			return false, err
		}
		if err := unstructured.SetNestedSlice(u.Object, validations, "spec", "validations"); err != nil {
			return false, err
		}
		return f.admin.Update(ctx, u) == nil, nil
	})
	if err != nil {
		t.Fatalf("set the validations of %s: %v", policy, err)
	}
}

// poll is eventually without failing the test: nil once try is nil.
func poll(try func() error) error {
	var last error
	err := wait.PollUntilContextTimeout(context.Background(), 100*time.Millisecond, settle, true, func(context.Context) (bool, error) {
		last = try()
		return last == nil, nil
	})
	if err != nil {
		return fmt.Errorf("not within %s: %w", settle, last)
	}
	return nil
}
