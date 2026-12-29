// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package semconv holds every telemetry attribute name TakeCare emits
// (ADR 0006): the OpenTelemetry GenAI semantic conventions it follows, and
// its own takecare.* namespace. No other package spells these names; a test
// enforces it. Moving to a newer convention version is a deliberate change
// here, noted in the CHANGELOG.
//
// Pinned conventions: open-telemetry/semantic-conventions-genai, the names of
// the GenAI registry at semantic-conventions v1.38.0 (status: Development).
// v1.38.0 adds the evaluation event the Psy's judge writes (spec 15 §6.4)
// and renames nothing this package holds.
// Note for the Doc (PR 4): agentgateway 1.6.0 still labels the provider
// gen_ai.system on its spans and metrics where these conventions say
// gen_ai.provider.name; correlating the operator's spans with the gateway's
// must read both.
package semconv

// GenAI attributes, as in the conventions.
const (
	GenAIOperationName  = "gen_ai.operation.name"
	GenAIAgentName      = "gen_ai.agent.name"
	GenAIAgentID        = "gen_ai.agent.id"
	GenAIConversationID = "gen_ai.conversation.id"
	GenAIProviderName   = "gen_ai.provider.name"
	GenAIRequestModel   = "gen_ai.request.model"
	GenAIToolName       = "gen_ai.tool.name"
	GenAIToolCallID     = "gen_ai.tool.call.id"
	GenAIUsageInput     = "gen_ai.usage.input_tokens"
	GenAIUsageOutput    = "gen_ai.usage.output_tokens"

	// GenAISystemLegacy is what agentgateway 1.6.0 emits for the provider.
	GenAISystemLegacy = "gen_ai.system"

	// The evaluation event's attributes (v1.38.0): the metric's name
	// (<grid>/<criterion>), the score, and its explanation (the quote,
	// only under captureContent).
	GenAIEvaluationName        = "gen_ai.evaluation.name"
	GenAIEvaluationScoreValue  = "gen_ai.evaluation.score.value"
	GenAIEvaluationExplanation = "gen_ai.evaluation.explanation"
)

// EventEvaluationResult is the evaluation event (v1.38.0): one per
// criterion a judge scored, parented to the evaluated invoke_agent span.
const EventEvaluationResult = "gen_ai.evaluation.result"

// Operation names.
const (
	OperationInvokeAgent = "invoke_agent"
	OperationChat        = "chat"
	OperationExecuteTool = "execute_tool"
)

// TakeCare attributes (ADR 0006, spec 02).
const (
	Role             = "takecare.role"
	Level            = "takecare.level"
	AlertName        = "takecare.alert.name"
	AlertFingerprint = "takecare.alert.fingerprint"
	Scenario         = "takecare.scenario"

	// RunOutcome is how the engine's run ended (completed, failed,
	// failed_after_answer, lost, timed_out), on the root span.
	RunOutcome = "takecare.run.outcome"
	// RunAttempt counts the starts of a run: a lost task is retried once.
	RunAttempt = "takecare.run.attempt"
	// RunTaskID is the engine's task of a run.
	RunTaskID = "takecare.run.task_id"
	// DegradedConnectors and DegradedReason say which sources a run went
	// without (issue #10: the run degrades and says so, in the trace too).
	DegradedConnectors = "takecare.degraded.connectors"
	DegradedReason     = "takecare.degraded.reason"
	// Confidence is the confidence recorded for a completed answer (high,
	// medium, low, unstated), on the root span.
	Confidence = "takecare.confidence"

	// Journal stamps the gateway's access log lines the Ranger's journal
	// keeps (spec 09 §7).
	Journal = "takecare.journal"
	// Caller is who called through the Rope as the approved list names
	// it, the entry's name, on a turn's trace (spec 16 §7, §12).
	Caller = "takecare.caller"
	// CallerIdentity is who called through the Rope as the token names
	// it, its issuer and subject ("iss sub"), on the Rope Gateway's
	// journal lines (spec 09 §7): the gateway knows the token, not the
	// entry names. Never the token itself. A key of its own, so that one
	// key never holds two kinds of value.
	CallerIdentity = "takecare.caller_identity"

	// A turn of the Guide (spec 16 §12), on the turn's root span: the
	// conversation's mode (lead-climber, full) and channel (rope, cli),
	// the turn's outcome (Answered, Asked, Refused, Failed) and the
	// number of sources the answer kept. Never the question or the answer.
	GuideMode    = "takecare.guide.mode"
	GuideChannel = "takecare.guide.channel"
	GuideOutcome = "takecare.guide.outcome"
	GuideSources = "takecare.guide.sources"
	GuideDropped = "takecare.guide.sources_dropped"

	// A survey of the Intendant (spec 10 §10): its record and trigger, on
	// the root span; a ground listed (its connector, cluster and namespace
	// count) or the Map read (its entry count) on their spans; a layer's
	// counts on that layer's span.
	SurveyName       = "takecare.survey.name"
	SurveyTrigger    = "takecare.survey.trigger"
	SurveyConnector  = "takecare.survey.connector"
	SurveyCluster    = "takecare.survey.cluster"
	SurveyNamespaces = "takecare.survey.namespaces"
	SurveyEntries    = "takecare.survey.entries"
	SurveyLayer      = "takecare.survey.layer"
	SurveySeen       = "takecare.survey.seen"
	SurveyMatched    = "takecare.survey.matched"
	SurveyProposed   = "takecare.survey.proposed"
	SurveyNotSeen    = "takecare.survey.not_seen"
	SurveyProposals  = "takecare.survey.proposals"

	// A review of the Kiné (spec 11 §11): its record and trigger, on the
	// root span, and the number of actions it recorded.
	ReviewName    = "takecare.review.name"
	ReviewTrigger = "takecare.review.trigger"
	ReviewActions = "takecare.review.actions"

	// A maintenance of the Mécano (spec 12 §15): its record and trigger,
	// on the root span; the collector's counts on its span; the findings
	// and pull requests it recorded; the propose canary's connector. Never
	// a repository's content.
	MaintenanceName         = "takecare.maintenance.name"
	MaintenanceTrigger      = "takecare.maintenance.trigger"
	MaintenanceComponents   = "takecare.maintenance.components"
	MaintenanceBlindSpots   = "takecare.maintenance.blind_spots"
	MaintenanceFindings     = "takecare.maintenance.findings"
	MaintenancePullRequests = "takecare.maintenance.pull_requests"
	MaintenanceConnector    = "takecare.maintenance.connector"

	// A review of the Coach (spec 19 §15): its record and trigger, on the
	// root span; the metrics connector whose rule was checked; what the
	// collector found and could not see, on its span and each layer's; a
	// catalogue query's id, and how many were asked and answered, on that
	// query's span. Never an answer, nor a peak's name.
	PeakReviewName       = "takecare.peakreview.name"
	PeakReviewTrigger    = "takecare.peakreview.trigger"
	PeakReviewConnector  = "takecare.peakreview.connector"
	PeakReviewLayer      = "takecare.peakreview.layer"
	PeakReviewFindings   = "takecare.peakreview.findings"
	PeakReviewBlindSpots = "takecare.peakreview.blind_spots"
	PeakReviewQuery      = "takecare.peakreview.query"
	PeakReviewAsked      = "takecare.peakreview.asked"
	PeakReviewAnswered   = "takecare.peakreview.answered"

	// A sweep of the Pisteur (spec 17 §12), on the root span "pisteur
	// sweep": its outcome, the open findings in all, and the counts by
	// family and severity as "family/severity=n"; a check's id, state and
	// count on that check's span. Never an evidence value.
	PisteurOutcome    = "takecare.pisteur.outcome"
	PisteurOpen       = "takecare.pisteur.open"
	PisteurCounts     = "takecare.pisteur.counts"
	PisteurCheck      = "takecare.pisteur.check"
	PisteurCheckState = "takecare.pisteur.check.state"
	PisteurCheckCount = "takecare.pisteur.check.count"

	// The call rule's canary (spec 10 §8), on its span: what the gateway
	// did (refused, let-through, pending) and the tools/call's HTTP status
	// (0 when none came back), the OpenTelemetry HTTP attribute.
	CallRuleVerdict        = "takecare.call_rule.verdict"
	HTTPResponseStatusCode = "http.response.status_code"

	// A person's action (ADR 0023), on a span of its own: the action
	// (verdict, pause, pause_end, pause_ignored), its value (a verdict's
	// value, a pause's end time or why it is ignored), its target
	// (<kind>/<name>), and for a verdict the judged run's trace (also the
	// span's link). Never the person's name; the note only with
	// captureContent.
	HumanAction            = "takecare.human_action.action"
	HumanActionValue       = "takecare.human_action.value"
	HumanActionTarget      = "takecare.human_action.target"
	HumanActionTargetTrace = "takecare.human_action.target_trace_id"
	HumanActionNote        = "takecare.human_action.note"
)

// SpanHumanAction names the span of a person's action (ADR 0023).
const SpanHumanAction = "takecare.human_action"

// Human actions (ADR 0023), the values of HumanAction.
const (
	ActionVerdict      = "verdict"
	ActionPause        = "pause"
	ActionPauseEnd     = "pause_end"
	ActionPauseIgnored = "pause_ignored"
)

// Span events of an investigation (spec 02).
const (
	EventAlertAccepted          = "alert.accepted"
	EventInvestigationStarted   = "investigation.started"
	EventInvestigationCompleted = "investigation.completed"
	// EventInvestigationRetried: a lost task was started again.
	EventInvestigationRetried = "investigation.retried"
	// EventInvestigationResumed: the operator restarted during the run and
	// follows the task again under the same trace; the first root span is
	// lost with the process that held it.
	EventInvestigationResumed = "investigation.resumed"
	EventDiagnosisPublished   = "diagnosis.published"
)

// The Mécano's metrics (spec 12 §15). No label holds an id.
const (
	// MetricMaintenances counts the maintenances ended, per Mécano,
	// trigger and result.
	MetricMaintenances = "takecare_maintenances_total"
	// MetricFleetFindings is the findings of each Mécano's last completed
	// maintenance, per kind.
	MetricFleetFindings = "takecare_fleet_findings"
	// MetricProposals counts the Mécano's propose_change calls, per Mécano
	// and the propose server's result read from the run's history:
	// opened, reused or refused.
	MetricProposals = "takecare_proposals_total"
)

// The Coach's metrics (spec 19 §15). No label holds an id or a peak's name.
const (
	// MetricPeakReviews counts the peak reviews ended, per Coach, trigger
	// and result.
	MetricPeakReviews = "takecare_peak_reviews_total"
	// MetricPeakFindings is the findings of each Coach's last completed
	// review, per layer and severity.
	MetricPeakFindings = "takecare_peak_findings"
	// MetricPeakReadiness is each Coach's coming peaks, per verdict.
	MetricPeakReadiness = "takecare_peak_readiness"
	// MetricCoachCollect is how long the collections take, per Coach.
	MetricCoachCollect = "takecare_coach_collect_duration_seconds"
)

// The Pisteur's metrics (spec 17 §12). No label holds an id.
const (
	// MetricPisteurFindings is the open findings of the last completed
	// sweep, per family, severity and check: the Psy's report reads it.
	MetricPisteurFindings = "takecare_pisteur_findings"
	// MetricPisteurResolved counts the findings resolved, per family and
	// check.
	MetricPisteurResolved = "takecare_pisteur_findings_resolved_total"
	// MetricPisteurBlindSpots is 1 per check and blind spot reason of the
	// last completed sweep.
	MetricPisteurBlindSpots = "takecare_pisteur_blind_spots"
	// MetricPisteurSweeps counts the sweeps, per outcome.
	MetricPisteurSweeps = "takecare_pisteur_sweeps_total"
	// MetricPisteurSweepDuration is how long the sweeps take.
	MetricPisteurSweepDuration = "takecare_pisteur_sweep_duration_seconds"
)

// MetricEquipmentRefused is the number of roles, per kind (TakeCareDoc…)
// and piece (mcpServer, instructions), with a piece the equipment list
// left out, or would under Audit (spec 18 §5.5).
const MetricEquipmentRefused = "takecare_equipment_refused"

// The staff's metrics, for the dashboards: what each role is now, and what
// its runs cost. A role is named by its kind, in the label `role` like on
// the Doc's and the runs' metrics, and its name, never an id; `name`
// appears on these metrics only, the older series keep their labels.
const (
	// MetricRoleInfo is 1 per role, from its status: role (the role's
	// kind), name, effective level and Ready (true, false, unknown).
	MetricRoleInfo = "takecare_role_info"
	// MetricUsageTokens counts the tokens of the finished runs, per role
	// kind, role name and type (input without the cache reads,
	// cached_input, output: the three add up to the run's tokens), added
	// once per run from its status.usage.
	MetricUsageTokens = "takecare_usage_tokens_total"
	// MetricUsageCost counts the estimated cost of the finished runs, per
	// role kind, role name and currency, added once per run from its
	// status.usage.
	MetricUsageCost = "takecare_usage_cost_total"
)

// ServiceName is the operator's OpenTelemetry resource service.name.
const ServiceName = "takecare-operator"
