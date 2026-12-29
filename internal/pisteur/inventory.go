// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package pisteur

import (
	"cmp"
	"slices"

	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"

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
	// BibImage is the Bib sidecar's pinned image, the operator's own flag
	// (ADR 0030, decision 9); empty when unknown.
	BibImage string
	// The TakeCareConnectors, by name.
	Connectors map[string]*v1alpha1.TakeCareConnector
	// The tools each MCP authorization policy the operator rendered
	// admits, by policy name; absent when the policy is not there, nil
	// when its expression is not an allow-list the operator writes.
	AllowLists map[string][]string
	// RoleRoutes are the routes of TakeCare's roles, by Role.Key, each
	// with its own Bib policy: what AGT-02 reads for TakeCare's agents
	// (ADR 0030, decision 9).
	RoleRoutes map[string][]RoleRoute
	// BibIssuer is the cluster's issuer, which every Bib policy must name;
	// empty while the operator has not read it.
	BibIssuer string
	// OperatorSubject is the operator's own subject: the one a role's A2A
	// route admits, and the Intendant's and the Mécano's MCP routes besides
	// their agent (ADR 0030, decision 5).
	OperatorSubject string
	// The NetworkPolicies of the namespaces read.
	NetworkPolicies []networkingv1.NetworkPolicy
	// The target port each Service of the operator's namespace maps a port
	// to, by Service name and port: for the collector's rule (§5.4).
	ServicePorts map[string]map[int32]int32

	// MCPServers are the MCP servers of the namespaces read: the Services
	// of the operator's namespace and the customer's a connector names or
	// that say they serve MCP, and the RemoteMCPServers.
	MCPServers []MCPServer
	// The Roles and RoleBindings of the namespaces read.
	Roles        []rbacv1.Role
	RoleBindings []rbacv1.RoleBinding
	// The ClusterRoleBindings, and the ClusterRoles they or a RoleBinding
	// bind to an agent's or an MCP server's ServiceAccount, read through a
	// kubernetes connector with the readRBAC opt-in when ClusterRBACRead.
	ClusterRoles        []rbacv1.ClusterRole
	ClusterRoleBindings []rbacv1.ClusterRoleBinding
	ClusterRBACRead     bool
	// ClusterRBACReason says why they were not read: ConnectorMissing when
	// empty.
	ClusterRBACReason v1alpha1.CheckBlindSpotReason

	// Entities maps an object, "<namespace>/<Kind>/<name>" as a Map
	// entry's kubernetes source names it (spec 08), to the key of the
	// entry that declares it, read through connectors.map; nil without a
	// Map.
	Entities map[string]v1alpha1.EntityKey
	// MapNotRead says the bound Map could not be read: every finding's
	// entity is empty.
	MapNotRead bool
	// MapKeysSkipped counts the Map's keys that are no entity key the API
	// admits (v1alpha1.EntityKey): left out, so the findings of their
	// objects carry no entity.
	MapKeysSkipped int

	// NotRead are the namespaces of the scope no bound connector reads.
	NotRead []string
	// Blind are the other blind spots the collector met, by check: a
	// connector it could not reach, a kind it may not list.
	Blind map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason
}

// AddBlind records a blind spot of these checks, each reason once.
func (inv *Inventory) AddBlind(reason v1alpha1.CheckBlindSpotReason, checks ...v1alpha1.PisteurCheck) {
	if inv.Blind == nil {
		inv.Blind = map[v1alpha1.PisteurCheck][]v1alpha1.CheckBlindSpotReason{}
	}
	for _, c := range checks {
		if !slices.Contains(inv.Blind[c], reason) {
			inv.Blind[c] = append(inv.Blind[c], reason)
		}
	}
}

// Normalize puts what the collector read in one order, whatever order the
// cache listed it in: the agents and the MCP servers by kind, namespace
// and name, their pods, the NetworkPolicies, Roles and RoleBindings by
// namespace and name. The same objects then give the same findings, the
// pod an evidence names and the 16 evidences a finding keeps included
// (spec 17 §5).
func (inv *Inventory) Normalize() {
	slices.SortStableFunc(inv.Agents, func(a, b Agent) int { return compareRef(a.Ref, b.Ref) })
	for i := range inv.Agents {
		sortPods(inv.Agents[i].Pods)
	}
	slices.SortStableFunc(inv.MCPServers, func(a, b MCPServer) int { return compareRef(a.Ref, b.Ref) })
	for i := range inv.MCPServers {
		sortPods(inv.MCPServers[i].Pods)
	}
	sortObjects(inv.NetworkPolicies)
	sortObjects(inv.Roles)
	sortObjects(inv.RoleBindings)
	sortObjects(inv.ClusterRoles)
	sortObjects(inv.ClusterRoleBindings)
	slices.Sort(inv.NotRead)
}

func compareRef(a, b v1alpha1.ObjectReference) int {
	return cmp.Or(cmp.Compare(a.Group, b.Group), cmp.Compare(a.Kind, b.Kind),
		cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
}

func sortPods(pods []Pod) {
	slices.SortStableFunc(pods, func(a, b Pod) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})
}

// sortObjects sorts Kubernetes objects by namespace and name.
func sortObjects[T any, P interface {
	*T
	GetNamespace() string
	GetName() string
}](s []T) {
	slices.SortStableFunc(s, func(a, b T) int {
		pa, pb := P(&a), P(&b)
		return cmp.Or(cmp.Compare(pa.GetNamespace(), pb.GetNamespace()), cmp.Compare(pa.GetName(), pb.GetName()))
	})
}

// MCPServer is an MCP server: a Service, whose pods are read, or a kagent
// RemoteMCPServer, read by its URL.
type MCPServer struct {
	Ref v1alpha1.ObjectReference
	// URL is a RemoteMCPServer's spec.url; empty for a Service.
	URL string
	// Field is the path in the object that makes it an MCP server: the
	// URL, the port named mcp or the label; empty for a Service a
	// connector names.
	Field string
	// Connector names the TakeCareConnector that names this server; empty
	// when none does.
	Connector string
	// Pods are the pods a Service selects.
	Pods []Pod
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
	// Sidecar is the Bib sidecar the Agent declares: set when its one
	// extra container is named bib.SidecarName, nil otherwise.
	Sidecar *Sidecar
}

// AgentTools are the tools an agent is given on one MCP server.
type AgentTools struct {
	// Server is the name the tools' mcpServer reference gives; for an
	// entry naming no tool server, the agent it calls or #<index>.
	Server string
	// Group, Kind and Namespace are the reference's apiGroup, kind and
	// namespace, as the agent writes them (empty when it writes none).
	Group, Kind, Namespace string
	Names                  []string
}

// remote says whether the reference names a RemoteMCPServer of the
// agent's namespace (v1alpha2 McpServerTool: apiGroup kagent.dev or
// empty, the agent's namespace unless it names one): the only reference
// AGT-04 places, by that server's URL.
func (t *AgentTools) remote(namespace string) bool {
	return (t.Group == kagentGroup || t.Group == "") && t.Kind == kindRemoteMCPServer && (t.Namespace == "" || t.Namespace == namespace)
}

// Role is a TakeCare role, as AGT-04 reads it.
type Role struct {
	Kind      string
	Name      string
	Namespace string
	// Level is the level the role works at (status.level).
	Level    v1alpha1.Level
	ActTools []string
	// Beside and Alone name the MCP routes the operator calls, beside the
	// agent and alone, for a role whose routes differ (the Coach's,
	// coach.OperatorRoutes).
	Beside map[string]bool
	Alone  string
	// Unverified is set on the role an agent's labels claim when the
	// agent is not that role's (its name or owner namespace do not
	// match): Level is then Apprentice and ActTools empty, and AGT-04
	// reads no allow-list for it.
	Unverified bool
}

// Key is the role's key in RoleRoutes: its namespace, kind and name.
func (r *Role) Key() string { return r.Namespace + "/" + r.Kind + "." + r.Name }

// RoleRoute is one route of a TakeCare role and its Bib policy,
// <route>-bib.
type RoleRoute struct {
	Name string
	// Kind is what the route serves: RouteModel, RouteMCP or RouteA2A.
	Kind string
	// Bib is the route's own Bib policy; nil when there is none.
	Bib *BibPolicy
}

// What a role's route serves.
const (
	RouteModel = "model"
	RouteMCP   = "mcp"
	RouteA2A   = "a2a"
)

// BibPolicy is a route's Bib policy as the gateway holds it.
type BibPolicy struct {
	Name string
	// Verdict is empty when the gateway accepted the policy whole at its
	// generation; otherwise why not (roleagent.Verdict).
	Verdict string
	// Targets are its targetRefs, an HTTPRoute by its name, any other kind
	// as kind/name.
	Targets []string
	// Mode is its JWT authentication's mode; Audiences its providers'
	// audiences, Issuers their issuers; Expressions its rule's.
	Mode        string
	Audiences   []string
	Issuers     []string
	Expressions []string
}

// Pod is an agent's pod: its labels and its variables' names. The
// collector drops every value before the pod reaches the inventory.
type Pod struct {
	Name      string
	Namespace string
	Labels    map[string]string
	// ServiceAccount is the ServiceAccount the pod runs as.
	ServiceAccount string
	// Images are its containers' and init containers' images.
	Images []Image
	Env    []EnvName
	// SecretEnvFrom are the paths of the containers that take variables
	// from a whole Secret (envFrom): their names are not in the pod spec,
	// so AGT-03 cannot read them.
	SecretEnvFrom []string
}

// Image is the image a container names, with the container's path in the
// pod: spec.containers[server], spec.initContainers[setup].
type Image struct {
	Container string
	Image     string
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
