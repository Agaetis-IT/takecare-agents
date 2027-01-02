// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// MaxConnectorName is the longest name of a connector with a type other
// than report: its gateway backend carries the name as a label value (63).
// A report connector has no backend. The CEL rule on TakeCareConnector
// states the same number; a test keeps them equal. It holds at creation.
const MaxConnectorName = 63

// MessageConnectorName is the refusal of a longer name, by the API server
// and, for a connector stored past it, on its status.
const MessageConnectorName = "a connector's name is at most 63 characters unless its only type is report: its gateway backend carries the name as a label"

// ConnectorType says what a connector gives access to (ADR 0008).
// +kubebuilder:validation:Enum=cluster;metrics;logs;knowledge;changes;tickets;report;map;history;cloud;code;releases;cost
type ConnectorType string

// Connector types.
const (
	ConnectorCluster   ConnectorType = "cluster"
	ConnectorMetrics   ConnectorType = "metrics"
	ConnectorLogs      ConnectorType = "logs"
	ConnectorKnowledge ConnectorType = "knowledge"
	ConnectorChanges   ConnectorType = "changes"
	ConnectorTickets   ConnectorType = "tickets"
	ConnectorReport    ConnectorType = "report"
	// ConnectorMap is the Map (spec 08); its tools are read only.
	ConnectorMap ConnectorType = "map"
	// ConnectorHistory is TakeCare's own records, investigations and
	// reviews, read by the Kiné (spec 11 §4).
	ConnectorHistory ConnectorType = "history"
	// ConnectorCloud reads a ground without Kubernetes through its
	// provider's control plane, within spec.reach (ADR 0021).
	ConnectorCloud ConnectorType = "cloud"
	// ConnectorCode reads Git repositories: manifests, charts and GitOps
	// definitions (spec 12 §5). A code connector with spec.propose set
	// opens pull requests instead (spec 12 §6).
	ConnectorCode ConnectorType = "code"
	// ConnectorReleases reads what versions exist and when release cycles
	// end (spec 12 §7.1): the Mécano's collector reads it, never an agent.
	ConnectorReleases ConnectorType = "releases"
	// ConnectorCost reads what namespaces and workloads cost, from an
	// OpenCost (spec 20 §3.1): the Nutri's collector reads it, never an
	// agent.
	ConnectorCost ConnectorType = "cost"
)

// ToolClass classifies an MCP tool.
// +kubebuilder:validation:Enum=read;propose;act
type ToolClass string

// Tool classes.
const (
	ToolRead    ToolClass = "read"
	ToolPropose ToolClass = "propose"
	ToolAct     ToolClass = "act"
)

// TakeCareConnectorSpec declares one MCP server reachable through the gateway (spec 05).
// +kubebuilder:validation:XValidation:rule="!('report' in self.types) || self.types.size() == 1",message="a report connector has no other type: its tools are never given to agents"
// +kubebuilder:validation:XValidation:rule="!('report' in self.types) || has(self.report)",message="a connector of type report must declare spec.report"
// +kubebuilder:validation:XValidation:rule="!has(self.report) || 'report' in self.types",message="spec.report is only valid for a connector of type report"
// +kubebuilder:validation:XValidation:rule="!('cluster' in self.types) || has(self.kubernetes)",message="a connector of type cluster must declare spec.kubernetes"
// +kubebuilder:validation:XValidation:rule="!has(self.kubernetes) || 'cluster' in self.types",message="spec.kubernetes is only valid for a connector of type cluster"
// +kubebuilder:validation:XValidation:rule="!('cloud' in self.types) || has(self.reach)",message="a connector of type cloud must declare spec.reach"
// +kubebuilder:validation:XValidation:rule="!has(self.reach) || 'cloud' in self.types",message="spec.reach is only valid for a connector of type cloud"
// +kubebuilder:validation:XValidation:rule="!has(self.propose) || ('code' in self.types && has(self.mcp.addon))",message="spec.propose is only valid for a connector of type code served by an add-on"
// +kubebuilder:validation:XValidation:rule="!has(self.cluster) || (has(self.mcp.url) && !has(self.mcp.addon) && self.mcp.url.startsWith('https://') && 'cluster' in self.types)",message="cluster needs an https mcp.url, no addon, and the cluster type"
type TakeCareConnectorSpec struct {
	// +kubebuilder:validation:MinItems=1
	// +listType=set
	Types []ConnectorType `json:"types"`

	// +optional
	Description string `json:"description,omitempty"`

	MCP MCPSpec `json:"mcp"`

	// What the server's ServiceAccount may read. Type cluster only.
	// +optional
	Kubernetes *KubernetesSpec `json:"kubernetes,omitempty"`

	// A workload cluster read through its front (ADR 0016): type cluster by
	// mcp.url only, reached with mTLS.
	// +optional
	Cluster *ClusterSpec `json:"cluster,omitempty"`

	// What of a ground without Kubernetes the connector reads. Type cloud
	// only (ADR 0021 §5).
	// +optional
	Reach *Reach `json:"reach,omitempty"`

	// Overrides of the default tool classification.
	// +listType=map
	// +listMapKey=name
	// +optional
	Tools []ToolOverride `json:"tools,omitempty"`

	// Adapter and destinations. Type report only.
	// +optional
	Report *ReportSpec `json:"report,omitempty"`

	// The forge write of a propose add-on (spec 12 §6): the token's Secret
	// and the repositories it may open pull requests on, repeated from the
	// add-on's configuration for review. Type code, add-on only.
	// +optional
	Propose *ProposeSpec `json:"propose,omitempty"`
}

// ProposeSpec declares where a propose add-on may open pull requests.
type ProposeSpec struct {
	// The Secret holding one write token per repository, mounted on the
	// propose server only; the operator never reads it.
	TokenSecretRef SecretRef `json:"tokenSecretRef"`

	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	// +listType=map
	// +listMapKey=repository
	Repositories []ProposeRepository `json:"repositories"`
}

// ProposeRepository is a repository on a forge.
type ProposeRepository struct {
	// +kubebuilder:validation:Enum=github;gitlab
	Forge string `json:"forge"`
	// The forge's REST API, for example https://api.github.com or
	// https://gitlab.com/api/v4. No user information: a credential has no
	// place in a connector's spec.
	// +kubebuilder:validation:MaxLength=2048
	// +kubebuilder:validation:Pattern=`^https://[^\s/?#@]+([/?#][^\s]*)?$`
	APIURL string `json:"apiURL"`
	// owner/name on GitHub, the project's full path on GitLab. A segment
	// is never . or .. (on a forge's REST path it would change the
	// endpoint called), and the name has no .git suffix, which GitLab
	// refuses in a project path.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9_.-]*[A-Za-z0-9_-][A-Za-z0-9_.-]*(/[A-Za-z0-9_.-]*[A-Za-z0-9_-][A-Za-z0-9_.-]*)+$`
	// +kubebuilder:validation:XValidation:rule="!self.endsWith('.git')",message="repository is the forge's path, without a .git suffix"
	Repository string `json:"repository"`
	// The files a pull request may change in this repository: globs
	// relative to its root. `*` matches within one path segment, a `**`
	// segment matches zero or more segments; no other wildcard. A file
	// matching none is refused by the propose server and by the propose
	// route. Without paths, nothing is proposed on this repository (the
	// Mécano names it in its blind spots). The server's built-in list of
	// build and CI files is refused whatever paths allow (spec 12 §6.2).
	// The route's rule holds every listed repository's paths in one
	// expression, which the gateway caps at 16384 characters: past it,
	// the Mécano renders no propose route and names the connector in its
	// blind spots (spec 12 §6.4).
	// +kubebuilder:validation:MaxItems=8
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=128
	// +kubebuilder:validation:items:Pattern=`^[A-Za-z0-9_.*-]+(/[A-Za-z0-9_.*-]+)*$`
	// +kubebuilder:validation:XValidation:rule="self.all(p, !p.split('/').exists(s, s == '.' || s == '..' || s.lowerAscii() == '.git' || (s.contains('**') && s != '**')))",message="paths: no ., .. or .git segment, and ** only as a whole segment"
	// +listType=set
	// +optional
	Paths []string `json:"paths,omitempty"`
}

// MCPSpec locates the MCP server: an add-on of the chart, or an external URL.
// +kubebuilder:validation:XValidation:rule="has(self.addon) != has(self.url)",message="set exactly one of addon and url"
// +kubebuilder:validation:XValidation:rule="!has(self.headersFrom) || has(self.url)",message="headersFrom is only valid with url"
// +kubebuilder:validation:XValidation:rule="!has(self.headersFrom) || (has(self.url) && self.url.startsWith('https://'))",message="headersFrom needs an https:// url: a credential never crosses the network in clear text"
type MCPSpec struct {
	// +kubebuilder:validation:MinLength=1
	// +optional
	Addon string `json:"addon,omitempty"`

	// +kubebuilder:validation:Pattern=`^https?://[^\s]+$`
	// +optional
	URL string `json:"url,omitempty"`

	// Headers taken from Secrets, for example an Authorization token. The
	// gateway sends them too, at most eight (its limit). Each Secret must
	// carry the label takecare.agaetis.fr/connector-credential set to this
	// connector's name, and none may be one of the platform's own Secrets;
	// otherwise the connector is not reached and gets no backend. Requires
	// an https:// url.
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=8
	// +optional
	HeadersFrom []HeaderFrom `json:"headersFrom,omitempty"`
}

// HeaderFrom sets an HTTP header from a Secret key.
type HeaderFrom struct {
	// An HTTP header name (the gateway's pattern).
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:Pattern="^[A-Za-z0-9!#$%&'*+\\-.^_\\x60|~]+$"
	Name         string       `json:"name"`
	SecretKeyRef SecretKeyRef `json:"secretKeyRef"`
}

// Reach is what of a ground without Kubernetes a cloud connector reads
// (ADR 0018 §1), one block per provider; azure is the only one.
type Reach struct {
	// +required
	Azure *AzureReach `json:"azure"`
}

// AzureReach is a list of subscriptions of one tenant, each whole or
// narrowed to resource groups (ADR 0021 §5). Azure compares IDs and names
// regardless of case, so do the uniqueness rules and coverage; the API
// stores what was written.
type AzureReach struct {
	// The Microsoft Entra tenant, a GUID.
	// +kubebuilder:validation:MaxLength=36
	// +kubebuilder:validation:Pattern=`^[0-9a-fA-F]{8}-([0-9a-fA-F]{4}-){3}[0-9a-fA-F]{12}$`
	TenantID string `json:"tenantID"`

	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:XValidation:rule="self.all(s, self.exists_one(t, t.id.lowerAscii() == s.id.lowerAscii()))",message="subscription IDs are unique regardless of case"
	// +listType=map
	// +listMapKey=id
	Subscriptions []AzureSubscription `json:"subscriptions"`
}

// AzureSubscription is a subscription of the reach: the whole of it, or
// only the listed resource groups.
type AzureSubscription struct {
	// The subscription ID, a GUID.
	// +kubebuilder:validation:MaxLength=36
	// +kubebuilder:validation:Pattern=`^[0-9a-fA-F]{8}-([0-9a-fA-F]{4}-){3}[0-9a-fA-F]{12}$`
	ID string `json:"id"`

	// Only these resource groups; unset, the whole subscription. At most
	// 32: the case-folded uniqueness rule is quadratic in the groups and
	// counted for each of the 64 subscriptions, and 64 groups exceed the API
	// server's CEL cost budget for one rule (2.9 times over, Kubernetes
	// 1.37), so the CRD would not install.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:XValidation:rule="self.all(g, self.exists_one(h, h.lowerAscii() == g.lowerAscii()))",message="resource group names are unique regardless of case"
	// +listType=set
	// +optional
	ResourceGroups []ResourceGroupName `json:"resourceGroups,omitempty"`
}

// ResourceGroupName is an Azure resource group name: 1 to 90 characters,
// letters and digits in the Unicode sense (Char.IsLetterOrDigit: Lu, Ll,
// Lt, Lm, Lo, Nd), underscores, hyphens, periods and parentheses, not
// ending with a period.
// +kubebuilder:validation:MaxLength=90
// +kubebuilder:validation:Pattern=`^[-_.()\p{Lu}\p{Ll}\p{Lt}\p{Lm}\p{Lo}\p{Nd}]{0,89}[-_()\p{Lu}\p{Ll}\p{Lt}\p{Lm}\p{Lo}\p{Nd}]$`
type ResourceGroupName string

// ClusterSpec names a workload cluster and the TLS material that reaches
// its front, from Secrets in the connector's namespace.
type ClusterSpec struct {
	// The name the cluster is registered under, unique among the
	// connectors; it qualifies the cluster's namespaces.
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`

	TLS ClusterTLS `json:"tls"`

	// The Secret (key token, in the connector's namespace) holding the
	// bearer token this cluster's Alertmanager presents to the intake: it
	// identifies the alert's cluster (ADR 0016 §5).
	// +optional
	AlertTokenSecretRef *SecretRef `json:"alertTokenSecretRef,omitempty"`
}

// ClusterTLS is the mTLS material of a cluster connector.
type ClusterTLS struct {
	// The Secret holding ca.crt, the CA the front's certificate chains to.
	CASecretRef SecretRef `json:"caSecretRef"`
	// The Secret holding tls.crt and tls.key, the client certificate the
	// gateway and the operator present.
	ClientCertSecretRef SecretRef `json:"clientCertSecretRef"`
	// The name sent as SNI and verified in the front's certificate; the
	// URL's host by default.
	// +optional
	ServerName string `json:"serverName,omitempty"`
}

// SecretRef names a Secret in the referring object's namespace.
type SecretRef struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// KubernetesSpec bounds the read-only RBAC generated for a cluster connector.
type KubernetesSpec struct {
	// +kubebuilder:validation:MinItems=1
	// +listType=set
	Namespaces []Namespace `json:"namespaces"`

	// Resources beyond the defaults, for example custom resources.
	// +optional
	ExtraResources []ResourceRef `json:"extraResources,omitempty"`

	// ReadNodePools says that the server may read Karpenter's NodePools,
	// cluster-wide (the chart's opt-in of the same name). It grants nothing
	// by itself: the Coach then asks for them, and the operator checks that
	// the server sees the kind.
	// +optional
	ReadNodePools bool `json:"readNodePools,omitempty"`
}

// ResourceRef names a resource of an API group (the core group is empty).
// Secrets, the pod subresources the read-only guard forbids (spec 04),
// ServiceAccount tokens and the kubelet proxy cannot be declared, as the
// charts refuse them: a connector reads, and never reads credentials.
// +kubebuilder:validation:XValidation:rule="!(self.resource in ['secrets', 'pods/exec', 'pods/attach', 'pods/portforward', 'serviceaccounts/token', 'nodes/proxy'])",message="secrets, pods/exec, pods/attach, pods/portforward, serviceaccounts/token and nodes/proxy cannot be read by a connector (read-only guard)"
type ResourceRef struct {
	// An API group name; empty for the core group.
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*)?$`
	// +optional
	Group string `json:"group,omitempty"`
	// A resource name, lower case, with an optional subresource.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(/[a-z]+)?$`
	Resource string `json:"resource"`
}

// ToolOverride sets the class of a tool, its content mark, or both, by
// name; an unset field keeps the discovered value (ADR 0014 §5).
// +kubebuilder:validation:XValidation:rule="has(self.class) || has(self.content)",message="a tool override sets a class, a content mark, or both"
type ToolOverride struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// +optional
	Class ToolClass `json:"class,omitempty"`
	// Marks the tool as content (its result carries payload); unset keeps
	// the add-on's or the server's classification.
	// +optional
	Content *bool `json:"content,omitempty"`
}

// ReportSpec declares how a report connector publishes.
type ReportSpec struct {
	// +kubebuilder:validation:Enum=slack;log
	Adapter string `json:"adapter"`

	// +kubebuilder:validation:MinItems=1
	// +listType=map
	// +listMapKey=name
	Destinations []Destination `json:"destinations"`
}

// Destination is a named place to publish to.
type Destination struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// +kubebuilder:validation:MinLength=1
	Target string `json:"target"`
}

// TakeCareConnectorStatus is the observed state of a connector.
type TakeCareConnectorStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// +listType=map
	// +listMapKey=name
	// +optional
	Tools []ToolStatus `json:"tools,omitempty"`

	// Number of discovered tools, for the TOOLS printer column.
	// +optional
	ToolCount int32 `json:"toolCount,omitempty"`

	// Overrides that relax a class, kept visible for review.
	// +listType=map
	// +listMapKey=name
	// +optional
	Overrides []ToolClassChange `json:"overrides,omitempty"`

	// +optional
	LastDiscovery *metav1.Time `json:"lastDiscovery,omitempty"`

	// The Map revision a map add-on serves, read from its status page.
	// +optional
	MapRevision string `json:"mapRevision,omitempty"`

	// The digest of the server's tool set, the same in both sessions of
	// the last discovery round (ADR 0029, spec 18 §3.2); empty when the
	// tool set is not pinnable (condition ToolsPinned).
	// +kubebuilder:validation:Pattern=`^(sha256:[0-9a-f]{64})?$`
	// +kubebuilder:validation:MaxLength=71
	// +optional
	ToolsDigest string `json:"toolsDigest,omitempty"`
}

// ToolStatus is a discovered tool and its class.
type ToolStatus struct {
	Name  string    `json:"name"`
	Class ToolClass `json:"class"`
	// Content tools enter a role's allow-list only when the role lists
	// them in spec.contentTools (ADR 0014 §5).
	// +optional
	Content bool `json:"content,omitempty"`
	// Where the class comes from: the server's annotations (a server
	// TakeCare ships), untrusted (a customer's server by url: act until
	// spec.tools says otherwise), or an override in spec.tools.
	// +kubebuilder:validation:Enum=annotation;untrusted;override
	Source string `json:"source"`
	// The digest of this tool as the tool-set digest serializes it (ADR
	// 0029, spec 18 §3.2): the Intendant names the tools that changed
	// between two tool sets by it, never by their text.
	// +kubebuilder:validation:Pattern=`^sha256:[0-9a-f]{64}$`
	// +kubebuilder:validation:MaxLength=71
	// +optional
	Digest string `json:"digest,omitempty"`
}

// Sources of a tool's class in status.tools.
const (
	// ToolSourceAnnotation: the annotations of a server TakeCare ships.
	ToolSourceAnnotation = "annotation"
	// ToolSourceUntrusted: a customer's server by url, act until
	// spec.tools says otherwise.
	ToolSourceUntrusted = "untrusted"
	// ToolSourceOverride: spec.tools.
	ToolSourceOverride = "override"
)

// ToolClassChange records an override.
type ToolClassChange struct {
	Name string    `json:"name"`
	From ToolClass `json:"from"`
	To   ToolClass `json:"to"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:resource:scope=Namespaced,shortName=tcconnector,categories=takecare
// +kubebuilder:printcolumn:name="Types",type=string,JSONPath=`.spec.types`
// +kubebuilder:printcolumn:name="Tools",type=integer,JSONPath=`.status.toolCount`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="oldSelf.hasValue() || size(self.metadata.name) <= 63 || self.spec.types.all(t, t == 'report')",optionalOldSelf=true,message="a connector's name is at most 63 characters unless its only type is report: its gateway backend carries the name as a label"

// TakeCareConnector is one MCP server typed by what it gives access to.
type TakeCareConnector struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TakeCareConnectorSpec   `json:"spec"`
	Status TakeCareConnectorStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TakeCareConnectorList is a list of TakeCareConnector.
type TakeCareConnectorList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TakeCareConnector `json:"items"`
}
