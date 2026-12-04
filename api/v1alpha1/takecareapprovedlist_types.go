// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// TakeCareApprovedListSpec is what the customer's Git approves (ADR 0019):
// in its first shape, the identity providers whose tokens a caller may
// present and the callers themselves, each an issuer and a subject (the
// Bib, ADR 0026, spec 16 §8). Skills and prompts join it later,
// additively.
// +kubebuilder:validation:XValidation:rule="!has(self.callers) || self.callers.all(c, has(self.issuers) && self.issuers.exists(i, i.name == c.issuer))",message="a caller's issuer names an entry of issuers"
// +kubebuilder:validation:XValidation:rule="!has(self.callers) || self.callers.all(c, self.callers.exists_one(d, d.issuer == c.issuer && d.subject == c.subject))",message="an issuer and a subject name one caller only"
// +kubebuilder:validation:XValidation:rule="!has(self.issuers) || self.issuers.all(i, self.issuers.exists_one(j, j.issuer == i.issuer))",message="an issuer's iss is listed once"
type TakeCareApprovedListSpec struct {
	// The identity providers whose tokens the gateway accepts.
	// +kubebuilder:validation:MaxItems=8
	// +listType=map
	// +listMapKey=name
	// +optional
	Issuers []ApprovedIssuer `json:"issuers,omitempty"`

	// Who may call: a team's assistant or a person, each matched by the
	// issuer and the subject of its token.
	// +kubebuilder:validation:MaxItems=64
	// +listType=map
	// +listMapKey=name
	// +optional
	Callers []ApprovedCaller `json:"callers,omitempty"`
}

// ApprovedIssuer is one identity provider of the customer. Its keys are
// fetched by the gateway from jwksURL, never by the operator, and no key
// is stored here.
// +kubebuilder:validation:XValidation:rule="!has(self.caConfigMap) || isURL(self.jwksURL) && (size(url(self.jwksURL).getPort()) == 0 || (url(self.jwksURL).getPort().matches('^[0-9]{1,5}$') && int(url(self.jwksURL).getPort()) >= 1 && int(url(self.jwksURL).getPort()) <= 65535))",message="with caConfigMap, jwksURL's port, when given, is a number from 1 to 65535: the gateway reaches the host through a backend of that port"
type ApprovedIssuer struct {
	// DNS-1123 label, unique in the list, named by callers.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`

	// The tokens' iss claim, exactly: an https URL with a host.
	// +kubebuilder:validation:MaxLength=256
	// +kubebuilder:validation:Pattern=`^https://[^\s/?#@]+(/[^\s?#]*)?$`
	Issuer string `json:"issuer"`

	// Where the gateway fetches the issuer's keys: an https URL with a
	// host, no query and no fragment.
	// +kubebuilder:validation:MaxLength=1024
	// +kubebuilder:validation:Pattern=`^https://[^\s/?#@]+(/[^\s?#]*)?$`
	JWKSURL string `json:"jwksURL"`

	// The issuer's OpenID configuration, which the Rope's agent card
	// declares (A2A openIdConnect scheme): an https URL with a host.
	// +kubebuilder:validation:MaxLength=1024
	// +kubebuilder:validation:Pattern=`^https://[^\s/?#@]+(/[^\s?#]*)?$`
	DiscoveryURL string `json:"discoveryURL"`

	// The audience the tokens must carry for the Rope: a token issued for
	// another application is refused.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	// +kubebuilder:validation:Pattern=`^[!-~]+$`
	Audience string `json:"audience"`

	// The longest lifetime a token of this issuer may have, in minutes
	// (spec 16 §16, question 3). Defaults to 15.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=60
	// +kubebuilder:default=15
	// +optional
	MaxTokenLifetimeMinutes int32 `json:"maxTokenLifetimeMinutes,omitempty"`

	// The name of a ConfigMap, in the operator's namespace, whose ca.crt
	// key holds the PEM bundle of the private CA that signs the
	// certificate of jwksURL's host. Set it for an issuer behind a private
	// CA: the gateway then fetches the keys through a backend that
	// verifies the host with this CA alone. Empty: the gateway verifies
	// the host against its system's trusted roots. The gateway reads the
	// bundle; the operator only checks that the ConfigMap and its key are
	// there.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	// +optional
	CAConfigMap string `json:"caConfigMap,omitempty"`
}

// CallerKind says how a caller is served (spec 16 §5.2).
// +kubebuilder:validation:Enum=Assistant;Person
type CallerKind string

// Caller kinds.
const (
	// CallerAssistant is a team's assistant: served one turn per call.
	CallerAssistant CallerKind = "Assistant"
	// CallerPerson is a person: served in conversations.
	CallerPerson CallerKind = "Person"
)

// ApprovedCaller is one caller: an issuer's subject, and its kind. It
// carries no rate: the rate is the role's.
type ApprovedCaller struct {
	// DNS-1123 label, unique in the list, named by the roles that serve it.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`

	// How the caller is served, from this entry and never from the
	// request.
	Kind CallerKind `json:"kind"`

	// The name of an entry of issuers.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Issuer string `json:"issuer"`

	// The tokens' sub claim, exactly: printable ASCII, no space.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	// +kubebuilder:validation:Pattern=`^[!-~]+$`
	Subject string `json:"subject"`
}

// TakeCareApprovedListStatus is the list as the operator read it.
type TakeCareApprovedListStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// Issuers is the number of issuers listed.
	// +optional
	Issuers int32 `json:"issuers,omitempty"`

	// Callers is the number of callers listed.
	// +optional
	Callers int32 `json:"callers,omitempty"`
}

// ReasonListAccepted (Ready=True) and ReasonListInvalid (Ready=False): the
// list holds, or breaks, the rules of spec 16 §8, read again by the
// operator whatever the API server checked when it was stored.
const (
	ReasonListAccepted = "Accepted"
	ReasonListInvalid  = "Invalid"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:resource:scope=Cluster,shortName=tcapprovedlist,categories=takecare
// +kubebuilder:printcolumn:name="Issuers",type=integer,JSONPath=`.status.issuers`
// +kubebuilder:printcolumn:name="Callers",type=integer,JSONPath=`.status.callers`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="self.metadata.name == 'main'",message="the approved list is named main: there is one per platform"

// TakeCareApprovedList is what the customer approved, applied by its GitOps
// (ADR 0019, spec 16 §8). There is one, named main; the operator only reads
// it and reports it in its status.
type TakeCareApprovedList struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +optional
	Spec   TakeCareApprovedListSpec   `json:"spec,omitempty"`
	Status TakeCareApprovedListStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TakeCareApprovedListList is a list of TakeCareApprovedList.
type TakeCareApprovedListList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TakeCareApprovedList `json:"items"`
}
