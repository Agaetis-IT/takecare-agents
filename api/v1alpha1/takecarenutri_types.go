// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// KindTakeCareNutri is the Nutri's kind, as records name their role.
const KindTakeCareNutri = "TakeCareNutri"

// MaxNutriName is the longest name a Nutri can have (spec 20 §3): its
// engine agent, takecare-nutri-<name>, must stay a Kubernetes service name.
// 48 would fit; 47 is the Mécano's and the Coach's bound. The CEL rule on
// TakeCareNutri states the same number; a test keeps them equal. The rule
// holds at creation only (a name never changes).
const MaxNutriName = 47

// MessageNutriName is the refusal of a longer name, or of one with a dot,
// by the API server.
const MessageNutriName = "a Nutri's name is at most 47 characters, without a dot: its engine agent takecare-nutri-<name> is a Kubernetes service name (63)"

// Bounds of a Nutri (spec 20 §3). The markers below state the same numbers;
// a test keeps them equal.
const (
	// MaxNutriNamespaces bounds a Nutri's scope, as written and once its
	// entities are resolved: its routes' argument rules write the
	// namespaces literally.
	MaxNutriNamespaces = 64
	// MaxCostSources bounds connectors.cost.
	MaxCostSources = 4
)

// Conditions of a TakeCareNutri, besides the shared ones (spec 20 §3).
const (
	// ConditionRationRespected compares the last review's totals with the
	// Ration; absent without a Ration.
	ConditionRationRespected = "RationRespected"
	// ConditionPriced says whether the bound cost sources can price the
	// whole scope.
	ConditionPriced = "Priced"
)

// TakeCareNutriSpec configures the Nutri, the cost control role (spec 20):
// it weighs what a scope reserves and does not use, in quantities, and in
// money when an OpenCost prices it.
// +kubebuilder:validation:XValidation:rule="!has(self.scope.namespaces) || size(self.scope.namespaces) <= 64",message="a Nutri's scope names at most 64 namespaces"
// +kubebuilder:validation:XValidation:rule="!has(self.contentTools) || size(self.contentTools) == 0",message="the Nutri takes no contentTools: no tool it needs carries payload"
// +kubebuilder:validation:XValidation:rule="!has(self.ration) || !has(self.ration.monthly) || (has(self.connectors.cost) && size(self.connectors.cost) > 0)",message="ration.monthly needs connectors.cost: without a cost source, nothing gives a price to compare it with"
// +kubebuilder:validation:XValidation:rule="!has(self.report) || ((!has(self.report.apprentice) || size(self.report.apprentice) <= 253) && (!has(self.report.practitioner) || size(self.report.practitioner) <= 253))",message="a report destination is at most 253 characters"
type TakeCareNutriSpec struct {
	RoleCommonSpec `json:",inline"`

	// Connectors bound to the Nutri, by slot. The metrics and cluster
	// connectors are required, on the same cluster: one cluster per Nutri.
	Connectors NutriConnectors `json:"connectors"`

	// Destinations of the report connector, by level: a review or a team
	// channel, never a paging one.
	// +optional
	Report ReportDestinations `json:"report,omitempty"`

	// When the reviews run, as a cron expression in UTC, or "none" for no
	// planned review (reviews on demand go on). The controller parses it; a
	// schedule it cannot parse is reported in status.
	// +kubebuilder:default="0 6 * * 1"
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=100
	// +kubebuilder:validation:XValidation:rule="!self.contains('TZ=')",message="the schedule is in UTC: TZ= and CRON_TZ= are refused"
	// +kubebuilder:validation:XValidation:rule="self == 'none' || self.trim().lowerAscii() != 'none'",message="no planned review is written 'none', in lower case"
	// +optional
	Schedule string `json:"schedule,omitempty"`

	// What a review looks at, and what it takes for a finding.
	// +kubebuilder:default={}
	// +optional
	Review NutriReviewSettings `json:"review,omitempty"`

	// The currency the bound cost sources price in, as an ISO 4217 code.
	// OpenCost's answers carry none: this states it.
	// +kubebuilder:default=USD
	// +kubebuilder:validation:MaxLength=3
	// +kubebuilder:validation:Pattern=`^[A-Z]{3}$`
	// +optional
	Currency string `json:"currency,omitempty"`

	// The envelope the team validated for the scope, in reserved resources,
	// in money, or both. The Nutri says where the scope stands against it.
	// +optional
	Ration *NutriRation `json:"ration,omitempty"`
}

// NutriConnectors lists TakeCareConnector names, by slot (spec 20 §3).
type NutriConnectors struct {
	// The cluster's Prometheus, read by the collector only, never given to
	// the agent.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	Metrics string `json:"metrics"`
	// The objects of the same cluster.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	// +listType=set
	Cluster []string `json:"cluster"`
	// The OpenCost sources that price the scope. Without one, the Nutri
	// gives quantities and no money. Read by the collector only.
	// +kubebuilder:validation:MaxItems=4
	// +kubebuilder:validation:XValidation:rule="self.filter(s, !has(s.namespaces)).size() <= 1",message="at most one cost source goes without namespaces: it prices those the others do not name"
	// +kubebuilder:validation:XValidation:rule="self.all(a, !has(a.namespaces) || self.all(b, b.connector == a.connector || !has(b.namespaces) || !b.namespaces.exists(n, n in a.namespaces)))",message="a namespace is priced by one cost source: two name the same one"
	// +kubebuilder:validation:XValidation:rule="self.all(s, s.clusterId == self[0].clusterId)",message="every cost source names the same clusterId: one cluster per Nutri"
	// +listType=map
	// +listMapKey=connector
	// +optional
	Cost []NutriCostSource `json:"cost,omitempty"`
	// What the agent may read for context: who answers for a workload.
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	// +optional
	Map string `json:"map,omitempty"`
	// What the agent may read for context: the team's runbooks.
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	// +listType=set
	// +optional
	Knowledge []string `json:"knowledge,omitempty"`
	// The report connector: where the operator publishes the reviews.
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	// +optional
	Report string `json:"report,omitempty"`
}

// CostClusterID is the name an OpenCost gives a cluster (its CLUSTER_ID).
// +kubebuilder:validation:MaxLength=63
// +kubebuilder:validation:Pattern=`^[A-Za-z0-9._-]+$`
type CostClusterID string

// NutriCostSource is an OpenCost that prices the scope, or a part of it.
type NutriCostSource struct {
	// A connector of type cost.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	Connector string `json:"connector"`
	// The name that OpenCost gives this Nutri's cluster: default-cluster
	// unless its install says otherwise.
	ClusterID CostClusterID `json:"clusterId"`
	// The namespaces of the scope it prices. Unset: every one the other
	// sources do not name. One outside the scope is ignored, and said.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=64
	// +listType=set
	// +optional
	Namespaces []Namespace `json:"namespaces,omitempty"`
}

// NutriReviewSettings sets the Nutri's reviews.
// +kubebuilder:validation:XValidation:rule="!has(self.timeout) || (duration(self.timeout) > duration('0s') && duration(self.timeout) <= duration('2h'))",message="review.timeout is positive, at most 2h, in hours, minutes and seconds"
type NutriReviewSettings struct {
	// The time a review looks back over: the usage, the costs and the
	// agents' cost. In hours, minutes and seconds: a week is 168h.
	// +kubebuilder:default="168h"
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:XValidation:rule="self.matches('^([0-9]+[hms])+$') && duration(self) >= duration('30m') && duration(self) <= duration('720h')",message="a review's window is between 30m and 720h (30 days), in hours, minutes and seconds: a week is 168h, not 7d"
	// +optional
	Window *metav1.Duration `json:"window,omitempty"`
	// A review's deadline, counted from its start.
	// +kubebuilder:default="15m"
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:MaxLength=32
	// +optional
	Timeout *metav1.Duration `json:"timeout,omitempty"`
	// What every recommendation keeps above the usage, in percent.
	// +kubebuilder:default=20
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	// +optional
	Headroom *int32 `json:"headroom,omitempty"`
	// What a request must give back to be a finding.
	// +kubebuilder:default={}
	// +optional
	Thresholds NutriThresholds `json:"thresholds,omitempty"`
}

// NutriThresholds is the least a finding on requests gives back: the CPU or
// the memory per replica, and the percentage of the request.
type NutriThresholds struct {
	// A Kubernetes quantity, zero or more.
	// +kubebuilder:default="100m"
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:XValidation:rule="isQuantity(self) && !quantity(self).isLessThan(quantity('0'))",message="a threshold is a Kubernetes quantity, zero or more"
	// +optional
	CPU string `json:"cpu,omitempty"`
	// A Kubernetes quantity, zero or more.
	// +kubebuilder:default="128Mi"
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:XValidation:rule="isQuantity(self) && !quantity(self).isLessThan(quantity('0'))",message="a threshold is a Kubernetes quantity, zero or more"
	// +optional
	Memory string `json:"memory,omitempty"`
	// In percent of the request.
	// +kubebuilder:default=30
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	// +optional
	Relative *int32 `json:"relative,omitempty"`
}

// NutriRation is the envelope a team validated for the scope (spec 20 §7).
// Each line stated is compared on its own.
// +kubebuilder:validation:XValidation:rule="has(self.resources) || has(self.monthly)",message="a ration states resources, monthly or both"
type NutriRation struct {
	// The most the scope may reserve: with or without a cost source.
	// +optional
	Resources *RationResources `json:"resources,omitempty"`
	// The most the scope may cost a month, in spec.currency. Needs a cost
	// source.
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:Pattern=`^[0-9]+(\.[0-9]{1,6})?$`
	// +kubebuilder:validation:XValidation:rule="!self.matches('^0*([.]0*)?$')",message="ration.monthly is above zero"
	// +optional
	Monthly string `json:"monthly,omitempty"`
}

// RationResources is the Ration in reserved resources.
// +kubebuilder:validation:XValidation:rule="has(self.cpu) || has(self.memory) || has(self.storage)",message="ration.resources states cpu, memory or storage"
type RationResources struct {
	// The CPU requests of the scope's containers.
	// +optional
	CPU RationQuantity `json:"cpu,omitempty"`
	// Their memory requests, with a unit (160Gi): a bare number is bytes.
	// +optional
	Memory RationQuantity `json:"memory,omitempty"`
	// The sizes of the scope's volume claims, with a unit (1Ti): a bare
	// number is bytes.
	// +optional
	Storage RationQuantity `json:"storage,omitempty"`
}

// RationQuantity is a line of the Ration: a Kubernetes quantity above zero,
// written as a string ("40", 160Gi).
// +kubebuilder:validation:MaxLength=32
// +kubebuilder:validation:XValidation:rule="isQuantity(self) && quantity(self).isGreaterThan(quantity('0'))",message="a line of the ration is a Kubernetes quantity above zero"
type RationQuantity string

// TakeCareNutriStatus is the observed state of the Nutri.
type TakeCareNutriStatus struct {
	RoleStatus `json:",inline"`

	// The pause annotation's value as the operator first saw it (ADR
	// 0023); unset when the role carries none or an unreadable one.
	// +optional
	Pause *PauseStatus `json:"pause,omitempty"`

	// The last TakeCareCostReview started.
	// +optional
	LastReview string `json:"lastReview,omitempty"`
	// +optional
	LastReviewTime *metav1.Time `json:"lastReviewTime,omitempty"`
	// When the schedule runs the next review.
	// +optional
	NextReviewTime *metav1.Time `json:"nextReviewTime,omitempty"`

	// A due scheduled review that met a running one: the next review, one
	// at most, created when the current one ends. Kept in status, so that
	// a restart does not lose it.
	// +optional
	PendingTrigger CostReviewTrigger `json:"pendingTrigger,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:resource:scope=Namespaced,shortName=tcnutri,categories=takecare
// +kubebuilder:printcolumn:name="Level",type=string,JSONPath=`.status.level`
// +kubebuilder:printcolumn:name="Nickname",type=string,JSONPath=`.spec.displayName`,priority=1
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Last review",type=string,JSONPath=`.status.lastReview`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="oldSelf.hasValue() || (size(self.metadata.name) <= 47 && !self.metadata.name.contains('.'))",optionalOldSelf=true,message="a Nutri's name is at most 47 characters, without a dot: its engine agent takecare-nutri-<name> is a Kubernetes service name (63)"

// TakeCareNutri is the Nutri: it weighs what a part of a cluster reserves
// and does not use, and compares it with the Ration, read-only.
//
// Only the API is here so far. The controller that reads it comes next:
// until then, a TakeCareNutri is checked and stored, gets no status, and no
// review runs.
type TakeCareNutri struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TakeCareNutriSpec   `json:"spec"`
	Status TakeCareNutriStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TakeCareNutriList is a list of TakeCareNutri.
type TakeCareNutriList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TakeCareNutri `json:"items"`
}
