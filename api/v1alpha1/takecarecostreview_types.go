// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// MaxCostReviewName is the longest name a cost review can have (spec 20
// §4). The CEL rule on TakeCareCostReview states the same number; a test
// keeps them equal. The rule holds at creation only.
const MaxCostReviewName = 63

// MessageCostReviewName is the refusal of a longer name, by the API server.
const MessageCostReviewName = "a cost review's name is at most 63 characters"

// Bounds of a cost review's lists. The markers below state the same
// numbers; a test keeps them equal.
const (
	// MaxCostFindings bounds status.findings.
	MaxCostFindings = 100
	// MaxCostAgents bounds status.agents.
	MaxCostAgents = 100
	// MaxCostBlindSpots bounds status.blindSpots: 64 namespaces, each
	// blind for 15 families.
	MaxCostBlindSpots = 1000
)

// CostReviewTrigger says what started a cost review (spec 20 §4).
// +kubebuilder:validation:Enum=Schedule;OnDemand
type CostReviewTrigger string

// Cost review triggers.
const (
	// CostReviewTriggerSchedule: the Nutri's schedule.
	CostReviewTriggerSchedule CostReviewTrigger = "Schedule"
	// CostReviewTriggerOnDemand: a review created by hand.
	CostReviewTriggerOnDemand CostReviewTrigger = "OnDemand"
)

// NutriRef names the Nutri of a cost review, in the review's namespace.
type NutriRef struct {
	// +kubebuilder:validation:Enum=TakeCareNutri
	Kind string `json:"kind"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=47
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`
}

// TakeCareCostReviewSpec records what a review answers. The operator, or a
// person for an on-demand review, writes it once; it never changes.
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="the spec of a cost review is immutable"
type TakeCareCostReviewSpec struct {
	NutriRef NutriRef `json:"nutriRef"`

	// +kubebuilder:default=OnDemand
	// +optional
	Trigger CostReviewTrigger `json:"trigger,omitempty"`

	// The time the review looks back over. Empty on a review made by hand:
	// the Nutri's review.window when it starts.
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:XValidation:rule="self.matches('^([0-9]+[hms])+$') && duration(self) >= duration('30m') && duration(self) <= duration('720h')",message="a review's window is between 30m and 720h (30 days), in hours, minutes and seconds: a week is 168h, not 7d"
	// +optional
	Window *metav1.Duration `json:"window,omitempty"`

	// The Nutri's effective level when the review was created. Empty on a
	// review made by hand: the Nutri's effective level when it starts.
	// +optional
	Level Level `json:"level,omitempty"`

	// Silent reviews are never published (status only), for the bench.
	// +optional
	Silent bool `json:"silent,omitempty"`
}

// CostFigure is a figure the operator computed, written as a decimal
// string, with at most six decimals.
// +kubebuilder:validation:MaxLength=32
// +kubebuilder:validation:Pattern=`^-?[0-9]+(\.[0-9]{1,6})?$`
type CostFigure string

// CostCurrency is an ISO 4217 code.
// +kubebuilder:validation:MaxLength=3
// +kubebuilder:validation:Pattern=`^[A-Z]{3}$`
type CostCurrency string

// CostReviewWindow is the time a review read.
type CostReviewWindow struct {
	Start metav1.Time `json:"start"`
	End   metav1.Time `json:"end"`
	// How much of it the metrics cover, in percent. Unset when it could
	// not be measured.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	// +optional
	Covered *int32 `json:"covered,omitempty"`
}

// CostPricing says whether a review carries money (spec 20 §4).
// +kubebuilder:validation:Enum=Priced;NoCostSource;PricesUnavailable
type CostPricing string

// The states of a review's pricing.
const (
	// CostPriced: a bound source priced one namespace at least.
	CostPriced CostPricing = "Priced"
	// CostNoSource: the Nutri binds no cost source; quantities only.
	CostNoSource CostPricing = "NoCostSource"
	// CostPricesUnavailable: sources are bound and none gave a price.
	CostPricesUnavailable CostPricing = "PricesUnavailable"
)

// CostSourceUse is what a review took from one cost source.
type CostSourceUse struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Connector string        `json:"connector"`
	ClusterID CostClusterID `json:"clusterId"`
	// The namespaces of the scope it was asked to price.
	// +kubebuilder:validation:MaxItems=64
	// +listType=atomic
	// +optional
	Namespaces []Namespace `json:"namespaces,omitempty"`
	// The namespaces its entry names outside the scope.
	// +kubebuilder:validation:MaxItems=64
	// +listType=atomic
	// +optional
	Ignored []Namespace `json:"ignored,omitempty"`
}

// CostLine is a line of a review's totals or of its Ration.
// +kubebuilder:validation:MaxLength=16
type CostLine string

// The lines of the totals and of the Ration.
const (
	CostLineCPU     CostLine = "cpu"
	CostLineMemory  CostLine = "memory"
	CostLineStorage CostLine = "storage"
	// CostLineOther (totals): what OpenCost charges beside the three.
	CostLineOther CostLine = "other"
	// CostLineMonthly (Ration): the money.
	CostLineMonthly CostLine = "monthly"
)

// CostTotal is what the scope reserves and uses of one resource.
type CostTotal struct {
	// +kubebuilder:validation:Enum=cpu;memory;storage;other
	Resource CostLine `json:"resource"`
	// +optional
	Requested CostFigure `json:"requested,omitempty"`
	// The 95th percentile for the CPU, the maximum for the memory.
	// +optional
	Used CostFigure `json:"used,omitempty"`
	// +kubebuilder:validation:Enum=cores;GiB
	// +optional
	Unit string `json:"unit,omitempty"`
	// Only when priced. On the line other, it may be below zero: OpenCost's
	// total carries adjustments its lines do not.
	// +optional
	MonthlyCost CostFigure `json:"monthlyCost,omitempty"`
}

// CostQuantities are resources won back: cores, GiB and GiB. A zero is
// written, never left out.
type CostQuantities struct {
	CPU     CostFigure `json:"cpu"`
	Memory  CostFigure `json:"memory"`
	Storage CostFigure `json:"storage"`
}

// CostSavings sums what the findings win back, each object and resource
// once.
type CostSavings struct {
	Resources CostQuantities `json:"resources"`
	// True when some of the scope could not be read: these quantities, and
	// the requests in status.totals, are then the least there is.
	ResourcesIncomplete bool `json:"resourcesIncomplete"`
	// Only when priced, as the two fields below.
	// +optional
	Monthly CostFigure `json:"monthly,omitempty"`
	// +optional
	Currency CostCurrency `json:"currency,omitempty"`
	// True when a part of the scope has no price: it stands for
	// status.monthlyCost too.
	// +optional
	MonthlyIncomplete *bool `json:"monthlyIncomplete,omitempty"`
	// The SAVINGS column: the money when priced, else the quantities.
	// +kubebuilder:validation:MaxLength=253
	Label string `json:"label"`
}

// CostRationLine compares one stated line of the Ration with its total.
// +kubebuilder:validation:XValidation:rule="has(self.incomplete) && self.incomplete ? !has(self.total) && !has(self.used) : has(self.total) && has(self.used)",message="a line carries its total and its used percent, or is incomplete"
type CostRationLine struct {
	// +kubebuilder:validation:Enum=cpu;memory;storage;monthly
	Line CostLine `json:"line"`
	// The Ration's line, in cores, GiB or the currency.
	Ration CostFigure `json:"ration"`
	// In the same unit.
	// +optional
	Total CostFigure `json:"total,omitempty"`
	// The total over the Ration, in percent, rounded down.
	// +kubebuilder:validation:Minimum=0
	// +optional
	Used *int64 `json:"used,omitempty"`
	// The total is not known: a partial one would look like room left.
	// +optional
	Incomplete bool `json:"incomplete,omitempty"`
}

// CostRation is where the scope stands against the Ration.
type CostRation struct {
	// One per stated line, in the order cpu, memory, storage, monthly.
	// +kubebuilder:validation:MaxItems=4
	// +listType=map
	// +listMapKey=line
	Lines []CostRationLine `json:"lines"`
	// The RATION column: the line with the highest percent, the lines
	// over, or unknown.
	// +kubebuilder:validation:MaxLength=63
	Label string `json:"label"`
}

// CostAgent is what one of TakeCare's own agents used over the window.
type CostAgent struct {
	// Its role's kind.
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^TakeCare[A-Za-z]+$`
	Role string `json:"role"`
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	Name string `json:"name"`
	// +kubebuilder:validation:Minimum=0
	Tokens int64 `json:"tokens"`
	// Unset when its model has no pricing.
	// +optional
	Cost CostFigure `json:"cost,omitempty"`
	// +optional
	Currency CostCurrency `json:"currency,omitempty"`
}

// CostCheck is a check of the catalog (spec 20 §5). NUT-06 and NUT-07 are
// kept for later.
// +kubebuilder:validation:Enum=NUT-01;NUT-02;NUT-03;NUT-04;NUT-05;NUT-08
type CostCheck string

// The catalogue's checks.
const (
	CostCheckCPU            CostCheck = "NUT-01"
	CostCheckMemory         CostCheck = "NUT-02"
	CostCheckIdle           CostCheck = "NUT-03"
	CostCheckNeverAvailable CostCheck = "NUT-04"
	CostCheckNotMounted     CostCheck = "NUT-05"
	CostCheckReplicas       CostCheck = "NUT-08"
)

// CostFindingReason is a check's fixed key.
// +kubebuilder:validation:Enum=CPURequestAboveUsage;MemoryRequestAboveUsage;Idle;NeverAvailable;NotMounted;FixedReplicasAboveNeed
type CostFindingReason string

// The findings' reasons, one per check.
const (
	CostCPURequestAboveUsage    CostFindingReason = "CPURequestAboveUsage"
	CostMemoryRequestAboveUsage CostFindingReason = "MemoryRequestAboveUsage"
	CostIdle                    CostFindingReason = "Idle"
	CostNeverAvailable          CostFindingReason = "NeverAvailable"
	CostNotMounted              CostFindingReason = "NotMounted"
	CostFixedReplicas           CostFindingReason = "FixedReplicasAboveNeed"
)

// CostFloor says what set a recommendation.
// +kubebuilder:validation:Enum=none;Coach;Minimum
type CostFloor string

// The floors (spec 20 §8).
const (
	// CostFloorNone: the usage with its headroom.
	CostFloorNone CostFloor = "none"
	// CostFloorCoach: the Coach's floor.
	CostFloorCoach CostFloor = "Coach"
	// CostFloorMinimum: the least the Nutri ever recommends.
	CostFloorMinimum CostFloor = "Minimum"
)

// CostFloorReason says why the Coach's floor is not known: a reason of the
// Coach's floorIncomplete, or CoachNotReconciled.
// +kubebuilder:validation:Enum=NotReviewed;PeakChanged;ProjectionBlind;FloorTooLarge;ProjectionByReplicas;CoachNotReconciled
type CostFloorReason string

// CostFloorCoachNotReconciled says that the Coach's status is behind its
// spec. The other reasons are the Coach's own, FloorIncompleteReason.
const CostFloorCoachNotReconciled CostFloorReason = "CoachNotReconciled"

// CostAmounts are Kubernetes quantities: of a replica, or of a claim.
type CostAmounts struct {
	// +optional
	CPU *resource.Quantity `json:"cpu,omitempty"`
	// +optional
	Memory *resource.Quantity `json:"memory,omitempty"`
	// +optional
	Storage *resource.Quantity `json:"storage,omitempty"`
}

// CostRecommendation is what would do: requests per replica, or a number
// of replicas.
type CostRecommendation struct {
	// +optional
	CPU *resource.Quantity `json:"cpu,omitempty"`
	// +optional
	Memory *resource.Quantity `json:"memory,omitempty"`
	// +kubebuilder:validation:Minimum=0
	// +optional
	Replicas *int32 `json:"replicas,omitempty"`
}

// CostUnitPrice is what OpenCost charged a workload for one core, and for
// one GiB of memory, during one hour: its mean over the window.
type CostUnitPrice struct {
	// +optional
	CPUCoreHour CostFigure `json:"cpuCoreHour,omitempty"`
	// +optional
	MemoryGiBHour CostFigure `json:"memoryGiBHour,omitempty"`
}

// CostWonBack is what a finding wins back, all replicas together: cores,
// GiB and GiB.
type CostWonBack struct {
	// +optional
	CPU CostFigure `json:"cpu,omitempty"`
	// +optional
	Memory CostFigure `json:"memory,omitempty"`
	// +optional
	Storage CostFigure `json:"storage,omitempty"`
}

// CostSaving is what a finding wins back, and its price.
type CostSaving struct {
	Quantity CostWonBack `json:"quantity"`
	// Only when priced, as the currency.
	// +optional
	Monthly CostFigure `json:"monthly,omitempty"`
	// +optional
	Currency CostCurrency `json:"currency,omitempty"`
}

// CostFinding is one check's result, built by the collector; only its text
// is the agent's. It carries keys, names and quantities.
type CostFinding struct {
	// <check>/<namespace>/<kind>/<name>[/<container>], stable across
	// reviews; past 253 characters, <check>/<hash>.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^NUT-[0-9]{2}(/[A-Za-z0-9._-]+){1,4}$`
	ID     string            `json:"id"`
	Check  CostCheck         `json:"check"`
	Reason CostFindingReason `json:"reason"`
	Object ObjectReference   `json:"object"`
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +optional
	Container string `json:"container,omitempty"`
	// The window's mean, rounded up.
	// +kubebuilder:validation:Minimum=0
	// +optional
	Replicas *int32 `json:"replicas,omitempty"`
	// Per replica, or the claim's size.
	// +optional
	Requested *CostAmounts `json:"requested,omitempty"`
	// Per replica, of the busiest one; for NUT-08, of all the replicas
	// together.
	// +optional
	Used *CostAmounts `json:"used,omitempty"`
	// Unset when there is none: a workload idle or never available, a
	// claim never mounted, the Coach's floor not known, or a peak on.
	// +optional
	Recommended *CostRecommendation `json:"recommended,omitempty"`
	// Only when priced.
	// +optional
	UnitPrice *CostUnitPrice `json:"unitPrice,omitempty"`
	// +optional
	Saving *CostSaving `json:"saving,omitempty"`
	// +optional
	Floor CostFloor `json:"floor,omitempty"`
	// Why nothing is recommended when the Coach's floor is not known: the
	// Coach's own reason, or CoachNotReconciled when its status is behind
	// its spec.
	// +optional
	FloorReason CostFloorReason `json:"floorReason,omitempty"`
	// True inside the window of a peak the Coach prepares: no reduction
	// then.
	// +optional
	PeakWindow bool `json:"peakWindow,omitempty"`
	// +optional
	FirstSeen *metav1.Time `json:"firstSeen,omitempty"`
	// The agent's explanation.
	// +kubebuilder:validation:MaxLength=512
	// +optional
	Text string `json:"text,omitempty"`
}

// CostBlindSpotReason says why something was not weighed or priced: a
// closed list (spec 20 §5.7).
// +kubebuilder:validation:Enum=ConnectorMissing;ConnectorNotReady;MetricsRouteUnproven;KubeStateMetricsMissing;ContainerMetricsMissing;NetworkMetricsMissing;AnswerCut;SeriesBound;PartialWindow;CostRouteUnproven;CostSourceUnreachable;CostClusterUnknown;CostNoAllocation;CostAnswerTooLarge;CostWindowShort;CostNamespaceUnpriced;UsageNotScraped
type CostBlindSpotReason string

// The blind spots' reasons: of the reads, of the prices, of the agents'
// cost.
const (
	CostBlindConnectorMissing        CostBlindSpotReason = "ConnectorMissing"
	CostBlindConnectorNotReady       CostBlindSpotReason = "ConnectorNotReady"
	CostBlindMetricsRouteUnproven    CostBlindSpotReason = "MetricsRouteUnproven"
	CostBlindKubeStateMetricsMissing CostBlindSpotReason = "KubeStateMetricsMissing"
	CostBlindContainerMetricsMissing CostBlindSpotReason = "ContainerMetricsMissing"
	CostBlindNetworkMetricsMissing   CostBlindSpotReason = "NetworkMetricsMissing"
	CostBlindAnswerCut               CostBlindSpotReason = "AnswerCut"
	CostBlindSeriesBound             CostBlindSpotReason = "SeriesBound"
	CostBlindPartialWindow           CostBlindSpotReason = "PartialWindow"

	CostBlindRouteUnproven     CostBlindSpotReason = "CostRouteUnproven"
	CostBlindSourceUnreachable CostBlindSpotReason = "CostSourceUnreachable"
	CostBlindClusterUnknown    CostBlindSpotReason = "CostClusterUnknown"
	CostBlindNoAllocation      CostBlindSpotReason = "CostNoAllocation"
	CostBlindAnswerTooLarge    CostBlindSpotReason = "CostAnswerTooLarge"
	CostBlindWindowShort       CostBlindSpotReason = "CostWindowShort"
	CostBlindNamespaceUnpriced CostBlindSpotReason = "CostNamespaceUnpriced"

	CostBlindUsageNotScraped CostBlindSpotReason = "UsageNotScraped"
)

// CostBlindSpot is what a review could not weigh or price.
type CostBlindSpot struct {
	// Empty: the whole scope.
	// +optional
	Namespace Namespace `json:"namespace,omitempty"`
	// What was asked and not had, as the catalog names it. Empty: all
	// that the reason touches.
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9_-]+$`
	// +optional
	Family string              `json:"family,omitempty"`
	Reason CostBlindSpotReason `json:"reason"`
}

// CostRouteProof is what a review's canaries found on the argument rule of
// one cost route (spec 20 §6.4). It holds for the rule of that digest on
// that connector, and for no other.
type CostRouteProof struct {
	// The cost connector the route leads to.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Connector string `json:"connector"`
	// The digest of the rule the canaries met: its policy's UID and
	// generation, and its expression.
	// +kubebuilder:validation:MaxLength=71
	// +kubebuilder:validation:Pattern=`^sha256:[a-f0-9]{64}$`
	RuleDigest string              `json:"ruleDigest"`
	Verdict    MetricsRouteVerdict `json:"verdict"`
	// When the last canary was answered.
	CheckedAt metav1.Time `json:"checkedAt"`
}

// TakeCareCostReviewStatus is a review's run and what it weighed. Every
// figure is the operator's, never the model's. A money field that is not
// known is absent, never zero.
// +kubebuilder:validation:XValidation:rule="!has(self.phase) || self.phase in ['Queued', 'Running', 'Completed', 'Failed', 'Dropped']",message="phase must be Queued, Running, Completed, Failed or Dropped"
type TakeCareCostReviewStatus struct {
	RunStatus `json:",inline"`

	// The context ID of the review's last send to the engine, written
	// before the send: after an operator restart, the task that send may
	// have opened is looked up by it before any new send.
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9-]+$`
	// +optional
	SendContextID string `json:"sendContextID,omitempty"`

	// What the review's canaries found on the argument rule of its Nutri's
	// metrics route, written before any query. Unset when the review sent
	// no canary there.
	// +optional
	MetricsRoute *MetricsRouteProof `json:"metricsRoute,omitempty"`

	// What the review's canaries found on the argument rule of each of its
	// Nutri's cost routes, by connector, written before any price is read.
	// A route the review sent no canary to has no entry.
	// +kubebuilder:validation:MaxItems=4
	// +listType=map
	// +listMapKey=connector
	// +optional
	CostRoutes []CostRouteProof `json:"costRoutes,omitempty"`

	// When the figures were read.
	// +optional
	EvaluatedAt *metav1.Time `json:"evaluatedAt,omitempty"`

	// +optional
	Window *CostReviewWindow `json:"window,omitempty"`

	// +optional
	Pricing CostPricing `json:"pricing,omitempty"`

	// Which source was asked for which namespaces; empty without a cost
	// source.
	// +kubebuilder:validation:MaxItems=4
	// +listType=map
	// +listMapKey=connector
	// +optional
	CostSources []CostSourceUse `json:"costSources,omitempty"`

	// What the scope reserves and uses, and its cost a month when priced.
	// +kubebuilder:validation:MaxItems=4
	// +listType=map
	// +listMapKey=resource
	// +optional
	Totals []CostTotal `json:"totals,omitempty"`

	// The totals' sum, in the Nutri's currency. Only when priced.
	// +optional
	MonthlyCost CostFigure `json:"monthlyCost,omitempty"`

	// +optional
	Savings *CostSavings `json:"savings,omitempty"`

	// Absent without a Ration.
	// +optional
	Ration *CostRation `json:"ration,omitempty"`

	// TakeCare's own agents over the window, as the platform measured them.
	// +kubebuilder:validation:MaxItems=100
	// +listType=atomic
	// +optional
	Agents []CostAgent `json:"agents,omitempty"`

	// The agents past the first 100.
	// +kubebuilder:validation:Minimum=0
	// +optional
	AgentsOmitted int32 `json:"agentsOmitted,omitempty"`

	// The first 100, the largest saving first.
	// +kubebuilder:validation:MaxItems=100
	// +listType=atomic
	// +optional
	Findings []CostFinding `json:"findings,omitempty"`

	// Every finding, those omitted included: the FINDINGS column.
	// +kubebuilder:validation:Minimum=0
	// +optional
	FindingsTotal *int32 `json:"findingsTotal,omitempty"`

	// The findings past the first 100.
	// +kubebuilder:validation:Minimum=0
	// +optional
	FindingsOmitted int32 `json:"findingsOmitted,omitempty"`

	// The findings the report shows, by id, in the agent's order. Unset:
	// the first ten of findings.
	// +kubebuilder:validation:MaxItems=10
	// +kubebuilder:validation:items:MaxLength=253
	// +listType=atomic
	// +optional
	Top []string `json:"top,omitempty"`

	// The objects left out by the label takecare.agaetis.fr/nutri: ignore.
	// +kubebuilder:validation:Minimum=0
	// +optional
	Ignored int32 `json:"ignored,omitempty"`

	// The agent's text.
	// +kubebuilder:validation:MaxLength=2048
	// +optional
	Summary string `json:"summary,omitempty"`

	// What the review could not weigh or price, with the reason.
	// +kubebuilder:validation:MaxItems=1000
	// +listType=atomic
	// +optional
	BlindSpots []CostBlindSpot `json:"blindSpots,omitempty"`

	// The blind spots past the first 1,000.
	// +kubebuilder:validation:Minimum=0
	// +optional
	BlindSpotsOmitted int32 `json:"blindSpotsOmitted,omitempty"`

	// The publication through the Nutri's report connector: unset while
	// the operator still has to publish, or says why nothing is published.
	// +optional
	Published *Publication `json:"published,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:resource:scope=Namespaced,categories=takecare
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Trigger",type=string,JSONPath=`.spec.trigger`
// +kubebuilder:printcolumn:name="Findings",type=integer,JSONPath=`.status.findingsTotal`
// +kubebuilder:printcolumn:name="Savings",type=string,JSONPath=`.status.savings.label`
// +kubebuilder:printcolumn:name="Ration",type=string,JSONPath=`.status.ration.label`
// +kubebuilder:printcolumn:name="Published",type=boolean,JSONPath=`.status.published.ok`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="oldSelf.hasValue() || size(self.metadata.name) <= 63",optionalOldSelf=true,message="a cost review's name is at most 63 characters"

// TakeCareCostReview is one review by the Nutri: what its scope reserves
// and does not use, what that would win back, and where it stands against
// the Ration.
//
// Only the API is here so far. The controller that runs the reviews comes
// next: until then, a TakeCareCostReview is checked and stored, and never
// runs.
type TakeCareCostReview struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TakeCareCostReviewSpec   `json:"spec"`
	Status TakeCareCostReviewStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TakeCareCostReviewList is a list of TakeCareCostReview.
type TakeCareCostReviewList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TakeCareCostReview `json:"items"`
}
