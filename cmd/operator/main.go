// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Command operator runs the TakeCare operator: a controller-runtime manager
// that reconciles TakeCare resources. Controllers are registered from PR 2 on.
//
// The subcommand `gateway-api-crds` is what the takecare-crds chart's hook job
// runs: it installs the Gateway API CRDs embedded in this binary.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	crmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	takecarev1alpha1 "github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/alerts"
	"github.com/agaetis-it/takecare-agents/internal/bib"
	"github.com/agaetis-it/takecare-agents/internal/cachescope"
	"github.com/agaetis-it/takecare-agents/internal/controller/approvedlist"
	"github.com/agaetis-it/takecare-agents/internal/controller/coach"
	"github.com/agaetis-it/takecare-agents/internal/controller/connector"
	"github.com/agaetis-it/takecare-agents/internal/controller/demo"
	"github.com/agaetis-it/takecare-agents/internal/controller/equipment"
	"github.com/agaetis-it/takecare-agents/internal/controller/guide"
	"github.com/agaetis-it/takecare-agents/internal/controller/intendant"
	"github.com/agaetis-it/takecare-agents/internal/controller/investigation"
	"github.com/agaetis-it/takecare-agents/internal/controller/kine"
	"github.com/agaetis-it/takecare-agents/internal/controller/mecano"
	"github.com/agaetis-it/takecare-agents/internal/controller/pisteur"
	"github.com/agaetis-it/takecare-agents/internal/controller/platform"
	"github.com/agaetis-it/takecare-agents/internal/controller/ranger"
	"github.com/agaetis-it/takecare-agents/internal/controller/takecaredoc"
	"github.com/agaetis-it/takecare-agents/internal/controller/verdict"
	"github.com/agaetis-it/takecare-agents/internal/coverage"
	"github.com/agaetis-it/takecare-agents/internal/engine/kagent0103"
	"github.com/agaetis-it/takecare-agents/internal/gatewayapi"
	"github.com/agaetis-it/takecare-agents/internal/httpclient"
	"github.com/agaetis-it/takecare-agents/internal/httpserve"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
	"github.com/agaetis-it/takecare-agents/internal/roleagent"
	"github.com/agaetis-it/takecare-agents/internal/roleinfo"
	"github.com/agaetis-it/takecare-agents/internal/rope"
	"github.com/agaetis-it/takecare-agents/internal/runs"
	"github.com/agaetis-it/takecare-agents/internal/telemetry"
	"github.com/agaetis-it/takecare-agents/internal/usage"
)

// leaderElectionID names the Lease shared by the operator's replicas.
const leaderElectionID = "takecare-operator.takecare.agaetis.fr"

// config holds the operator's command-line configuration.
type config struct {
	metricsAddr    string
	probeAddr      string
	secureMetrics  bool
	enableHTTP2    bool
	leaderElection bool
	// operatorNamespace holds the platform's Secrets and the Gateway;
	// engineNamespace is the one namespace engine objects are written in.
	// Both come from the chart (Deployment env), so that the operator's
	// Roles and its behavior name the same namespaces.
	operatorNamespace string
	engineNamespace   string
	// operatorServiceAccount is the operator's own ServiceAccount, from the
	// downward API (OPERATOR_SERVICE_ACCOUNT): its Bib subject, admitted on
	// the routes it calls itself (ADR 0030, decision 5). The operator never
	// decodes its own token to learn it.
	operatorServiceAccount string
	// operatorDeployment names the operator's own Deployment, read for the
	// single-replica production gap.
	operatorDeployment string
	// alertsAddr serves the Alertmanager webhook (spec 02 §1), behind the
	// token of the Secret alertsTokenSecret.
	alertsAddr        string
	alertsTokenSecret string
	// investigationRetention is how long an ended investigation is kept,
	// and investigationMaxKept how many ended ones at most.
	investigationRetention time.Duration
	investigationMaxKept   int
	// reviewRetention is how long an ended review is kept.
	reviewRetention time.Duration
	// maintenanceRetention is how long an ended maintenance is kept; its
	// sweep lands with the Mécano's runner (spec 12 §14, lot M3).
	maintenanceRetention time.Duration
	// peakReviewRetention is how long an ended peak review is kept (spec 19
	// §16).
	peakReviewRetention time.Duration
	// verdictRetention is how long a person's verdict is kept (ADR 0023).
	verdictRetention time.Duration
	// demo runs the TakeCareDemo controller, with demoAppImage as
	// billing-api's image: the chart sets both with demo.enabled.
	demo         bool
	demoAppImage string
	// caBundle is the chart's CA bundle (Kind/name/key), which the gateway
	// is told to trust for a url connector's https server.
	caBundle string
	// ropeGateway is the Rope's Gateway the chart creates with
	// rope.enabled (ADR 0027); empty without the Rope.
	ropeGateway string
	// ropeHost, ropeService and ropePort are the Rope's public host and the
	// operator's Rope Service and port, its routes' backend (spec 16 §11).
	ropeHost    string
	ropeService string
	ropePort    int
	// conversationRetention is how long a conversation is kept after its
	// last turn, and conversationMaxKept how many per Guide (spec 16 §9).
	conversationRetention time.Duration
	conversationMaxKept   int
	// usageScrapeWait is how long after a run's end its last model calls
	// are in Prometheus (one scrape interval, spec 02 §5).
	usageScrapeWait time.Duration
	// bibSidecar is the Bib sidecar rendered into TakeCare's agents (ADR
	// 0030), from the chart's bibSidecar values.
	bibSidecar bib.Sidecar
}

// bibFlags registers the Bib sidecar's flags; parse turns them into
// cfg.bibSidecar once the flags are read.
// platformReaders adds to the manager what the platform controller reads
// outside its reconciles: the Prometheus probe, and the reader of the
// cluster's issuer and keys, read with the operator's own identity at
// start and every 5 minutes, which the Bib policies render (ADR 0030,
// decision 4). The manager starts them, so subscribing to the keys after
// this call misses nothing.
func platformReaders(mgr ctrl.Manager, promClient *http.Client) (*platform.PromProbe, *bib.Reader, error) {
	probe := &platform.PromProbe{Client: promClient}
	if err := mgr.Add(probe); err != nil {
		return nil, nil, fmt.Errorf("add the Prometheus probe: %w", err)
	}
	apiClient, err := rest.HTTPClientFor(mgr.GetConfig())
	if err != nil {
		return nil, nil, fmt.Errorf("API server HTTP client: %w", err)
	}
	keys := &bib.Reader{Fetch: bib.HTTPFetcher(apiClient, mgr.GetConfig().Host)}
	if err := mgr.Add(keys); err != nil {
		return nil, nil, fmt.Errorf("add the Bib's issuer reader: %w", err)
	}
	return probe, keys, nil
}

func bibFlags(fs *flag.FlagSet, cfg *config) (parse func() error) {
	var cpu, memory, limit string
	port := 0
	fs.StringVar(&cfg.bibSidecar.Image, "bib-sidecar-image", "",
		"The Bib sidecar's image, the agentgateway data-plane image pinned by digest (ADR 0030; required).")
	fs.StringVar(&cpu, "bib-sidecar-cpu-request", "10m", "The Bib sidecar's CPU request.")
	fs.StringVar(&memory, "bib-sidecar-memory-request", "32Mi", "The Bib sidecar's memory request.")
	fs.StringVar(&limit, "bib-sidecar-memory-limit", "128Mi", "The Bib sidecar's memory limit.")
	fs.IntVar(&port, "bib-sidecar-readiness-port", 15021, "The Bib sidecar's readiness port, on the pod's address, which serves /healthz/ready only.")
	return func() error {
		for _, q := range []struct {
			name, raw string
			into      *resource.Quantity
		}{{"bib-sidecar-cpu-request", cpu, &cfg.bibSidecar.CPURequest}, {"bib-sidecar-memory-request", memory, &cfg.bibSidecar.MemoryRequest}, {"bib-sidecar-memory-limit", limit, &cfg.bibSidecar.MemoryLimit}} {
			v, err := resource.ParseQuantity(q.raw)
			if err != nil {
				return fmt.Errorf("%s: %w", q.name, err)
			}
			*q.into = v
		}
		if port < 1 || port > 65535 {
			return errors.New("bib-sidecar-readiness-port must be from 1 to 65535")
		}
		cfg.bibSidecar.ReadinessPort = int32(port) //nolint:gosec // bounded above
		return cfg.bibSidecar.Validate()
	}
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		ctrl.Log.WithName("setup").Error(err, "Operator stopped")
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "gateway-api-crds" {
		return runGatewayAPICRDs(args[1:])
	}
	fs := flag.NewFlagSet("operator", flag.ContinueOnError)
	var cfg config
	fs.StringVar(&cfg.metricsAddr, "metrics-bind-address", ":8443",
		"Address the metrics endpoint binds to; 0 disables it.")
	fs.StringVar(&cfg.probeAddr, "health-probe-bind-address", ":8081",
		"Address the health and readiness probes bind to.")
	fs.BoolVar(&cfg.secureMetrics, "metrics-secure", true,
		"Serve metrics over HTTPS, behind Kubernetes authentication and authorization.")
	fs.BoolVar(&cfg.enableHTTP2, "enable-http2", false,
		"Enable HTTP/2 on the metrics server (off by default, see CVE-2023-44487).")
	fs.BoolVar(&cfg.leaderElection, "leader-elect", false,
		"Enable leader election, so that only one replica is active.")
	fs.StringVar(&cfg.operatorNamespace, "operator-namespace", os.Getenv("OPERATOR_NAMESPACE"),
		"Namespace of the operator, where the platform's Secrets and the Gateway live (default: OPERATOR_NAMESPACE).")
	fs.StringVar(&cfg.engineNamespace, "engine-namespace", os.Getenv("ENGINE_NAMESPACE"),
		"The one namespace engine objects are written in (default: ENGINE_NAMESPACE).")
	fs.StringVar(&cfg.alertsAddr, "alerts-bind-address", ":8080",
		"Address the Alertmanager webhook (POST /v1/alerts) binds to; 0 disables it.")
	fs.DurationVar(&cfg.investigationRetention, "investigation-retention", investigation.DefaultRetention,
		"How long an ended investigation is kept before it is deleted (spec 11 §5); Queued and Running ones are never deleted.")
	fs.IntVar(&cfg.investigationMaxKept, "investigation-max-kept", investigation.DefaultMaxKept,
		"How many ended investigations are kept at most; past it, the oldest ended go first, whatever their age.")
	fs.DurationVar(&cfg.reviewRetention, "review-retention", kine.DefaultReviewRetention,
		"How long an ended review is kept before it is deleted; each Kiné keeps its newest ended review.")
	fs.DurationVar(&cfg.maintenanceRetention, "maintenance-retention", mecano.DefaultMaintenanceRetention,
		"How long an ended maintenance is kept before it is deleted; each Mécano keeps its newest ended and newest published maintenances.")
	fs.DurationVar(&cfg.peakReviewRetention, "peak-review-retention", coach.DefaultReviewRetention,
		"How long an ended peak review is kept before it is deleted; each Coach keeps its newest ended review and, per declared peak, the newest review and the one its floor comes from.")
	fs.DurationVar(&cfg.verdictRetention, "verdict-retention", verdict.DefaultRetention,
		"How long a person's verdict is kept before it is deleted, whatever its target became.")
	fs.DurationVar(&cfg.usageScrapeWait, "usage-scrape-wait", 30*time.Second,
		"How long after a run ends its usage is read from Prometheus: one scrape interval of the gateway.")
	fs.StringVar(&cfg.alertsTokenSecret, connector.FlagAlertsTokenSecret, alerts.TokenSecretName,
		"Secret, in the operator namespace, whose key token is the webhook's bearer token.")
	fs.StringVar(&cfg.operatorDeployment, "operator-deployment", os.Getenv("OPERATOR_DEPLOYMENT"),
		"Name of the operator's Deployment, for the single-replica production gap (default: OPERATOR_DEPLOYMENT).")
	fs.BoolVar(&cfg.demo, "demo", false,
		"Run the TakeCareDemo controller (demo only: its rights come from the chart's demo Roles).")
	fs.StringVar(&cfg.demoAppImage, "demo-app-image", "",
		"Image of the demo application, billing-api (required with --demo).")
	fs.StringVar(&cfg.caBundle, "ca-bundle", "",
		"The chart's CA bundle as ConfigMap/<name>/<key> or Secret/<name>/<key> in the operator namespace; empty: the system's roots.")
	fs.StringVar(&cfg.ropeGateway, "rope-gateway", "",
		"The Rope's Gateway in the operator namespace (spec 16, ADR 0027), on which the Ranger renders its journal and request limit too; empty: no Rope.")
	fs.StringVar(&cfg.ropeHost, "rope-host", "",
		"The Rope's public host (the chart's rope.host), for each Guide's status.rope.url.")
	fs.StringVar(&cfg.ropeService, "rope-service", "takecare-operator-rope",
		"The operator's Rope Service in the operator namespace, the backend of the Guides' Rope routes.")
	fs.IntVar(&cfg.ropePort, "rope-port", 8444,
		"The operator's Rope port, on that Service.")
	fs.DurationVar(&cfg.conversationRetention, "conversation-retention", guide.DefaultConversationRetention,
		"How long a conversation is kept after its last turn (spec 16 §9).")
	fs.IntVar(&cfg.conversationMaxKept, "conversation-max-kept", guide.DefaultConversationMaxKept,
		"How many conversations each Guide keeps at most; past it, the oldest go first.")
	parseBib := bibFlags(fs, &cfg)
	zapOpts := zap.Options{}
	zapOpts.BindFlags(fs)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("parse flags: %w", err)
	}
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&zapOpts)))
	if cfg.maintenanceRetention <= 0 {
		return errors.New("maintenance-retention must be positive")
	}
	if cfg.peakReviewRetention <= 0 {
		return errors.New("peak-review-retention must be positive")
	}
	if cfg.verdictRetention <= 0 {
		return errors.New("verdict-retention must be positive")
	}
	if cfg.conversationRetention <= 0 || cfg.conversationMaxKept <= 0 {
		return errors.New("conversation-retention and conversation-max-kept must be positive")
	}
	if cfg.ropePort < 1 || cfg.ropePort > 65535 || (cfg.ropeGateway != "" && cfg.ropeHost == "") {
		return errors.New("rope-port must be a port, and rope-host is required with rope-gateway")
	}
	if err := parseBib(); err != nil {
		return err
	}

	scheme, err := newScheme()
	if err != nil {
		return err
	}
	restConfig, err := ctrl.GetConfig()
	if err != nil {
		return fmt.Errorf("load kubeconfig: %w", err)
	}
	if cfg.demo && cfg.demoAppImage == "" {
		return errors.New("demo-app-image is required with --demo")
	}
	if cfg.operatorNamespace == "" || cfg.engineNamespace == "" {
		return errors.New("operator-namespace and engine-namespace are required (the chart sets OPERATOR_NAMESPACE and ENGINE_NAMESPACE)")
	}
	if cfg.operatorServiceAccount = os.Getenv("OPERATOR_SERVICE_ACCOUNT"); cfg.operatorServiceAccount == "" {
		return errors.New("OPERATOR_SERVICE_ACCOUNT is required: the chart sets it to the operator's ServiceAccount, its Bib subject")
	}
	mgr, err := ctrl.NewManager(restConfig, managerOptions(cfg, scheme))
	if err != nil {
		return fmt.Errorf("create manager: %w", err)
	}
	traces, err := setupControllers(mgr, cfg)
	if err != nil {
		return err
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := traces.Shutdown(shutdownCtx); err != nil {
			ctrl.Log.Error(err, "trace exporter shutdown")
		}
	}()
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return fmt.Errorf("add health check: %w", err)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		return fmt.Errorf("add ready check: %w", err)
	}

	ctrl.Log.WithName("setup").Info("Starting manager")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		return fmt.Errorf("run manager: %w", err)
	}
	return nil
}

// staffMetrics registers the metrics of the roles' runs: their outcomes,
// what the finished ones cost, counted once per run, and what each role is
// now, read from the manager's cache at each scrape (the dashboards' staff
// view).
func staffMetrics(mgr ctrl.Manager) (*runs.Metrics, *usage.Metrics, error) {
	outcomes, err := runs.NewMetrics(crmetrics.Registry)
	if err != nil {
		return nil, nil, err
	}
	cost, err := usage.NewMetrics(crmetrics.Registry)
	if err != nil {
		return nil, nil, err
	}
	if err := roleinfo.Register(crmetrics.Registry, &roleinfo.Collector{Reader: mgr.GetClient(), Log: ctrl.Log.WithName("roleinfo")}); err != nil {
		return nil, nil, err
	}
	return outcomes, cost, nil
}

// roleRuns is what the Kiné's reviews and the Mécano's maintenances share
// with the other roles' runs: the A2A client, the run metrics, the usage
// source and the tracer.
type roleRuns struct {
	a2a     *kagent0103.Runs
	metrics *runs.Metrics
	usage   func(p *takecarev1alpha1.TakeCarePlatform) usage.Source
	counted *usage.Metrics
	tracer  trace.Tracer
	// bib renders the Bib of the role's agent; keys wakes the role when
	// the cluster's issuer or keys change, one subscription per role.
	bib  *roleagent.Bib
	keys *bib.Reader
	// agents is the engine's agents, shared by the role's controller and
	// its runs (engineAgents).
	agents *kagent0103.Agents
}

// operatorBib is the operator's own token, read at each call to a route
// whose Bib admits it (ADR 0030, decision 5), from the projected volume
// the chart mounts at bib.TokenPath.
var operatorBib = bib.TokenSource{Path: bib.TokenPath}

// engineAgents is the engine's agents behind every role's controller and
// runner, one for all of them: an agent whose objects drifted from its
// render is not ready to its runs either. Their Deployments are read
// live: a cached one could still show the previous rollout finished while
// the Agent already shows the new one.
func engineAgents(mgr ctrl.Manager) *kagent0103.Agents {
	return &kagent0103.Agents{Client: mgr.GetClient(), Live: mgr.GetAPIReader()}
}

// setupKine sets up the Kiné (spec 11): the retention of its reviews, its
// controller (its conditions, its scope, its routes on the gateway and the
// triggers of its reviews), and its reviews, queued as they come and run
// one per Kiné at a time.
func setupKine(mgr ctrl.Manager, cfg config, mcpClient *http.Client, rr roleRuns) error {
	metrics, err := kine.NewReviewMetrics(crmetrics.Registry)
	if err != nil {
		return err
	}
	if err := mgr.Add(&kine.Sweeper{
		Client: mgr.GetClient(), Namespace: cfg.operatorNamespace, Retention: cfg.reviewRetention,
	}); err != nil {
		return fmt.Errorf("add the review retention: %w", err)
	}
	if err := (&kine.Reconciler{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Recorder: mgr.GetEventRecorder("takecare-operator"),
		OperatorNamespace: cfg.operatorNamespace, EngineNamespace: cfg.engineNamespace,
		Engine: rr.agents, Models: &kagent0103.Models{Client: mgr.GetClient()},
		Lookup: &coverage.Lookup{MCP: &mcp.Client{HTTP: mcpClient}}, Metrics: metrics,
		Bib: rr.bib, BibEvents: rr.keys.Subscribe(),
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("set up the Kiné controller: %w", err)
	}
	reviews := runs.NewQueue(16)
	runner := &kine.Runner{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Namespace: cfg.operatorNamespace, Queue: reviews,
		Runs: rr.a2a, EngineKind: kagent0103.Kind, EngineNamespace: cfg.engineNamespace,
		RunMetrics: rr.metrics, Tracer: rr.tracer, Usage: rr.usage, ScrapeWait: cfg.usageScrapeWait, UsageMetrics: rr.counted,
		Retention: cfg.investigationRetention,
		// The publication (spec 11 §8), posted as the Doc's diagnoses are.
		Poster: &mcp.Client{HTTP: mcpClient}, Recorder: mgr.GetEventRecorder("takecare-operator"), Metrics: metrics,
		// The send waits for the agent's current rendering, read from the
		// kagent Agent the Kiné controller already watches.
		Agents: rr.agents,
	}
	// The queuer ends a Running review the runner does not hold at its
	// bound (spec 11 §6).
	if err := (&kine.ReviewQueuer{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Queue: reviews,
		Recorder: mgr.GetEventRecorder("takecare-operator"), Runs: runner, ScrapeWait: cfg.usageScrapeWait, Metrics: metrics,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("set up the review queue: %w", err)
	}
	if err := mgr.Add(runner); err != nil {
		return fmt.Errorf("add the review runner: %w", err)
	}
	return nil
}

// setupCoach sets up the Coach (spec 19): its controller (its conditions,
// its scope, the validity of its peaks, its routes on the gateway, its
// agent in the engine, the triggers of its reviews and its floor), the
// retention of its reviews, and its reviews, queued as they come and run
// one per Coach at a time; the collector reads through the Coach's routes
// on the gateway.
func setupCoach(mgr ctrl.Manager, cfg config, mcpClient, gatewayClient *http.Client, rr roleRuns) error {
	metrics, err := coach.NewReviewMetrics(crmetrics.Registry)
	if err != nil {
		return err
	}
	if err := (&coach.Reconciler{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Recorder: mgr.GetEventRecorder("takecare-operator"),
		OperatorNamespace: cfg.operatorNamespace, EngineNamespace: cfg.engineNamespace,
		Engine: rr.agents, Models: &kagent0103.Models{Client: mgr.GetClient()},
		Lookup: &coverage.Lookup{MCP: &mcp.Client{HTTP: mcpClient}},
		Bib:    rr.bib, BibEvents: rr.keys.Subscribe(), Metrics: metrics,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("set up the Coach controller: %w", err)
	}
	reviews := runs.NewQueue(16)
	runner := &coach.Runner{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Namespace: cfg.operatorNamespace, Queue: reviews,
		Caller: &mcp.Client{HTTP: mcpClient, Bib: operatorBib},
		// Each review proves its metrics route before it queries (spec 19
		// §11).
		Canary: &mcp.Client{HTTP: gatewayClient, Bib: operatorBib}, Bib: rr.bib,
		Runs: rr.a2a, EngineKind: kagent0103.Kind, EngineNamespace: cfg.engineNamespace,
		RunMetrics: rr.metrics, Usage: rr.usage, ScrapeWait: cfg.usageScrapeWait, UsageMetrics: rr.counted,
		// The send waits for the agent's current rendering, read from the
		// kagent Agent the Coach controller already watches.
		Agents: rr.agents,
		// The publication (spec 19 §10), posted as the Kiné's reviews are.
		Poster: &mcp.Client{HTTP: mcpClient}, Recorder: mgr.GetEventRecorder("takecare-operator"),
		Tracer: rr.tracer, Metrics: metrics,
	}
	// The queuer ends a Running review the runner does not hold at its
	// bound (spec 19 §9).
	if err := (&coach.ReviewQueuer{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Queue: reviews,
		Recorder: mgr.GetEventRecorder("takecare-operator"), Runs: runner, ScrapeWait: cfg.usageScrapeWait, Metrics: metrics,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("set up the peak review queue: %w", err)
	}
	if err := mgr.Add(runner); err != nil {
		return fmt.Errorf("add the peak review runner: %w", err)
	}
	if err := mgr.Add(&coach.Sweeper{
		Client: mgr.GetClient(), Namespace: cfg.operatorNamespace, Retention: cfg.peakReviewRetention,
	}); err != nil {
		return fmt.Errorf("add the peak review retention: %w", err)
	}
	return nil
}

// setupVerdicts sets up a person's verdicts (ADR 0023): each linked to its
// target once, and kept for its retention. The operator never creates one.
func setupVerdicts(mgr ctrl.Manager, cfg config, tracer trace.Tracer) error {
	if err := (&verdict.Reconciler{
		Client: mgr.GetClient(), Recorder: mgr.GetEventRecorder("takecare-operator"), Tracer: tracer,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("set up the verdict controller: %w", err)
	}
	if err := mgr.Add(&verdict.Sweeper{
		Client: mgr.GetClient(), Namespace: cfg.operatorNamespace, Retention: cfg.verdictRetention,
	}); err != nil {
		return fmt.Errorf("add the verdict retention: %w", err)
	}
	return nil
}

// setupMecano sets up the Mécano (spec 12): its controller (its
// conditions, its scope, its routes on the gateway, its agent in the
// engine and the trigger of its scheduled maintenances), the retention of
// its maintenances, and its maintenances, queued as they come and run one
// per Mécano at a time; the collector reads through the Mécano's routes on
// the gateway (spec 12 §4).
func setupMecano(mgr ctrl.Manager, cfg config, mcpClient, gatewayClient *http.Client, rr roleRuns) error {
	metrics, err := mecano.NewMaintenanceMetrics(crmetrics.Registry)
	if err != nil {
		return err
	}
	if err := (&mecano.Reconciler{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Recorder: mgr.GetEventRecorder("takecare-operator"),
		OperatorNamespace: cfg.operatorNamespace, EngineNamespace: cfg.engineNamespace,
		Engine: rr.agents, Models: &kagent0103.Models{Client: mgr.GetClient()},
		Lookup: &coverage.Lookup{MCP: &mcp.Client{HTTP: mcpClient}}, Metrics: metrics,
		Bib: rr.bib, BibEvents: rr.keys.Subscribe(),
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("set up the Mécano controller: %w", err)
	}
	if err := mgr.Add(&mecano.Sweeper{
		Client: mgr.GetClient(), Namespace: cfg.operatorNamespace, Retention: cfg.maintenanceRetention,
	}); err != nil {
		return fmt.Errorf("add the maintenance retention: %w", err)
	}
	maintenances := runs.NewQueue(16)
	runner := &mecano.Runner{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Namespace: cfg.operatorNamespace, Queue: maintenances,
		Runs: rr.a2a, EngineKind: kagent0103.Kind, EngineNamespace: cfg.engineNamespace,
		RunMetrics: rr.metrics, Tracer: rr.tracer, Usage: rr.usage, ScrapeWait: cfg.usageScrapeWait, UsageMetrics: rr.counted,
		Caller: &mcp.Client{HTTP: mcpClient, Bib: operatorBib}, Canary: &mcp.Client{HTTP: gatewayClient, Bib: operatorBib},
		Recorder: mgr.GetEventRecorder("takecare-operator"),
		// The publication on change (spec 12 §11), posted as the Kiné's
		// reviews are.
		Poster: &mcp.Client{HTTP: mcpClient}, Metrics: metrics,
		// The send waits for the agent's current rendering, read from the
		// kagent Agent the Mécano controller already watches.
		Agents: rr.agents,
	}
	// The queuer ends a Running maintenance the runner does not hold at
	// its bound.
	if err := (&mecano.MaintenanceQueuer{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Queue: maintenances,
		Recorder: mgr.GetEventRecorder("takecare-operator"), Runs: runner, ScrapeWait: cfg.usageScrapeWait, Metrics: metrics,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("set up the maintenance queue: %w", err)
	}
	if err := mgr.Add(runner); err != nil {
		return fmt.Errorf("add the maintenance runner: %w", err)
	}
	return nil
}

// setupAlerts adds the Doc's trigger: the Alertmanager webhook, on every
// replica, and the admission of its records into the leader's run queue.
func setupAlerts(mgr ctrl.Manager, cfg config, mcpClient *http.Client) error {
	alertMetrics, err := alerts.NewMetrics(crmetrics.Registry)
	if err != nil {
		return err
	}
	// The intake finds an incident's or a fingerprint's investigations
	// through a cache index, not by reading the namespace's.
	if err := alerts.IndexInvestigations(context.Background(), mgr.GetFieldIndexer()); err != nil {
		return err
	}
	if err := mgr.Add(&alertServer{addr: cfg.alertsAddr, handler: &alerts.Handler{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Indexed: true, TokenSecret: cfg.alertsTokenSecret,
		Namespace: cfg.operatorNamespace, Metrics: alertMetrics, Limit: alerts.NewLimiter(),
		Resolver: &alerts.MapResolver{Client: mgr.GetClient(), HTTP: mcpClient, Namespace: cfg.operatorNamespace},
	}}); err != nil {
		return fmt.Errorf("add the alert intake: %w", err)
	}
	return nil
}

// setupRanger wires the Ranger's Markers on the platform's Gateway (spec 09).
func setupRanger(mgr ctrl.Manager, cfg config, promClient *http.Client) error {
	rangerAlerts, err := ranger.NewAlertsMetric(crmetrics.Registry)
	if err != nil {
		return err
	}
	if err := (&ranger.Reconciler{
		Client: mgr.GetClient(), Recorder: mgr.GetEventRecorder("takecare-operator"),
		OperatorNamespace: cfg.operatorNamespace,
		RopeGateway:       cfg.ropeGateway,
		Alerts: &ranger.Alerts{Total: rangerAlerts, Source: func(url string) ranger.Querier {
			return usage.Prometheus{HTTP: promClient, URL: url}
		}},
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("set up the Ranger controller: %w", err)
	}
	return nil
}

// setupGuardrails wires the guardrails over the agent platform: the
// Ranger, then the Pisteur that sweeps what it guards.
func setupGuardrails(mgr ctrl.Manager, cfg config, promClient, mcpClient *http.Client, traces *telemetry.Provider, roleBib *roleagent.Bib) error {
	if err := setupRanger(mgr, cfg, promClient); err != nil {
		return err
	}
	return setupPisteur(mgr, cfg, mcpClient, traces.Tracer("github.com/agaetis-it/takecare-agents/internal/controller/pisteur"), roleBib)
}

// setupPisteur wires the Pisteur's sweeps (spec 17).
func setupPisteur(mgr ctrl.Manager, cfg config, mcpClient *http.Client, tracer trace.Tracer, roleBib *roleagent.Bib) error {
	metrics, err := pisteur.NewMetrics(crmetrics.Registry)
	if err != nil {
		return err
	}
	if err := (&pisteur.Reconciler{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Recorder: mgr.GetEventRecorder("takecare-operator"),
		Caller:            &mcp.Client{HTTP: mcpClient},
		OperatorNamespace: cfg.operatorNamespace, EngineNamespace: cfg.engineNamespace,
		BibImage: cfg.bibSidecar.Image, Bib: roleBib,
		Metrics: metrics, Tracer: tracer,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("set up the Pisteur controller: %w", err)
	}
	return nil
}

// setupApprovedList reports the approved list's status (spec 16 §8): the
// operator only reads the list.
func setupApprovedList(mgr ctrl.Manager) error {
	if err := (&approvedlist.Reconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("set up the approved list controller: %w", err)
	}
	return nil
}

// setupEquipmentList reports the equipment list's status and the refused
// gauge (spec 18 §3.1, §5.5): the operator only reads the list.
func setupEquipmentList(mgr ctrl.Manager, cfg config) error {
	refused, err := equipment.NewRefusedGauge(crmetrics.Registry)
	if err != nil {
		return err
	}
	if err := (&equipment.Reconciler{Client: mgr.GetClient(), OperatorNamespace: cfg.operatorNamespace, Refused: refused}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("set up the equipment list controller: %w", err)
	}
	return nil
}

// setupGuide sets up the Guide (spec 16): its controller (conditions,
// connectors, routes, agent, the Rope's route with the Bib), the
// retention of its conversations, and with the Rope its endpoint, on
// every replica, and its turns, queued and run on the leader.
func setupGuide(mgr ctrl.Manager, cfg config, mcpClient *http.Client, rr roleRuns) error {
	if err := mgr.Add(&guide.Sweeper{
		Client: mgr.GetClient(), Namespace: cfg.operatorNamespace,
		Retention: cfg.conversationRetention, MaxKept: cfg.conversationMaxKept,
	}); err != nil {
		return fmt.Errorf("add the conversation retention: %w", err)
	}
	if err := (&guide.Reconciler{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), OperatorNamespace: cfg.operatorNamespace, EngineNamespace: cfg.engineNamespace,
		Engine: rr.agents, Models: &kagent0103.Models{Client: mgr.GetClient()},
		Lookup: &coverage.Lookup{MCP: &mcp.Client{HTTP: mcpClient}},
		Bib:    rr.bib, BibEvents: rr.keys.Subscribe(),
		Rope:     guide.Rope{Gateway: cfg.ropeGateway, Host: cfg.ropeHost, Service: cfg.ropeService, Port: int32(cfg.ropePort)}, //nolint:gosec // checked as a port
		Recorder: mgr.GetEventRecorder("takecare-operator"),
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("set up the Guide controller: %w", err)
	}
	if cfg.ropeGateway == "" {
		return nil // no Rope: no endpoint, and no call to run
	}
	metrics, err := rope.NewMetrics(crmetrics.Registry)
	if err != nil {
		return err
	}
	turns := &guide.Turns{Queue: runs.NewQueue(guide.QueueCapacity)}
	if err := (&guide.Queuer{Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Turns: turns, Metrics: metrics}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("set up the turn queue: %w", err)
	}
	if err := mgr.Add(&guide.Runner{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Namespace: cfg.operatorNamespace, Turns: turns,
		Runs: rr.a2a, EngineKind: kagent0103.Kind, EngineNamespace: cfg.engineNamespace,
		RunMetrics: rr.metrics, Metrics: metrics, Tracer: rr.tracer, UsageMetrics: rr.counted,
		// A turn's send waits for the agent's current rendering, read from
		// the kagent Agent the Guide controller already watches.
		Agents: rr.agents,
	}); err != nil {
		return fmt.Errorf("add the turn runner: %w", err)
	}
	if err := mgr.Add(&alertServer{addr: fmt.Sprintf(":%d", cfg.ropePort), pattern: rope.Prefix, name: "the Rope's endpoint", limits: httpserve.Rope, handler: &rope.Server{
		Reader: mgr.GetClient(), APIReader: mgr.GetAPIReader(), Writer: mgr.GetClient(), Namespace: cfg.operatorNamespace, Host: cfg.ropeHost,
		Metrics: metrics, Tracer: rr.tracer,
	}}); err != nil {
		return fmt.Errorf("add the Rope's endpoint: %w", err)
	}
	return nil
}

// setupControllers wires every controller and runnable on the manager, in
// production and in the startup test alike: a type a controller watches
// that the scheme does not know fails here, not on the cluster.
func setupControllers(mgr ctrl.Manager, cfg config) (*telemetry.Provider, error) {
	// Outbound HTTP follows the customer's network: CA bundle and egress
	// proxy from the chart's global values, through the environment.
	network := httpclient.FromEnv(5 * time.Second)
	agents := engineAgents(mgr)
	promClient, err := network.New()
	if err != nil {
		return nil, fmt.Errorf("outbound HTTP client: %w", err)
	}
	probe, keys, err := platformReaders(mgr, promClient)
	if err != nil {
		return nil, err
	}
	// One stable tracer provider for the whole process, reconfigured by the
	// platform controller as the TakeCarePlatform changes (ADR 0006).
	traces := telemetry.New(network)
	otel.SetTracerProvider(traces)
	platformBib, docBib := keys.Subscribe(), keys.Subscribe()
	// The Bib of the other roles' agents: the same sidecar and keys, and the
	// operator's own subject on the routes it calls itself (ADR 0030).
	roleBib := &roleagent.Bib{Sidecar: cfg.bibSidecar, Keys: keys.Keys, Operator: bib.Subject(cfg.operatorNamespace, cfg.operatorServiceAccount)}
	platformReconciler := &platform.Reconciler{
		Bib: keys, BibEvents: platformBib,
		Client:             mgr.GetClient(),
		APIReader:          mgr.GetAPIReader(),
		Recorder:           mgr.GetEventRecorder("takecare-operator"),
		OperatorNamespace:  cfg.operatorNamespace,
		EngineNamespace:    cfg.engineNamespace,
		OperatorDeployment: cfg.operatorDeployment,
		Probe:              probe,
		Telemetry:          traces,
	}
	if err := platformReconciler.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("set up the platform controller: %w", err)
	}
	mcpClient, err := httpclient.FromEnv(30 * time.Second).New()
	if err != nil {
		return nil, fmt.Errorf("MCP HTTP client: %w", err)
	}
	if err := setupGuardrails(mgr, cfg, promClient, mcpClient, traces, roleBib); err != nil {
		return nil, err
	}
	if err := setupAlerts(mgr, cfg, mcpClient); err != nil {
		return nil, err
	}
	phases, err := investigation.NewPhaseMetric(crmetrics.Registry)
	if err != nil {
		return nil, err
	}
	confidences, err := investigation.NewConfidenceMetric(crmetrics.Registry)
	if err != nil {
		return nil, err
	}
	queue := runs.NewQueue(runs.DefaultCapacity)
	// The retention of ended investigations and reviews, on the leader
	// (spec 11 §5).
	if err := mgr.Add(&investigation.Sweeper{
		Client: mgr.GetClient(), Namespace: cfg.operatorNamespace,
		Retention: cfg.investigationRetention, MaxKept: cfg.investigationMaxKept,
	}); err != nil {
		return nil, fmt.Errorf("add the investigation retention: %w", err)
	}
	// The Doc's runs, on the leader: A2A through the gateway, one shared
	// client whose timeout bounds one call (a run is followed by polling).
	a2aClient, err := httpclient.FromEnv(30 * time.Second).New()
	if err != nil {
		return nil, fmt.Errorf("A2A HTTP client: %w", err)
	}
	// Every role's A2A route admits the operator alone (ADR 0030, decision
	// 5): its runs and the Doc's agent-card probe carry its own token once
	// the route's Bib policy is in force.
	a2aBib := &roleagent.A2ABib{Reader: mgr.GetClient(), Token: operatorBib}
	a2aRuns := &kagent0103.Runs{HTTP: a2aClient, Bib: a2aBib}
	runMetrics, usageMetrics, err := staffMetrics(mgr)
	if err != nil {
		return nil, err
	}
	duration, err := investigation.NewDurationMetric(crmetrics.Registry)
	if err != nil {
		return nil, err
	}
	// Usage from the gateway's metrics on the platform's Prometheus, and
	// publication through the report connector (spec 02 §4, §5).
	usageSource := func(p *takecarev1alpha1.TakeCarePlatform) usage.Source {
		if p.Spec.Observability.Metrics == nil || p.Spec.Observability.Metrics.PrometheusURL == "" {
			return nil
		}
		return usage.Prometheus{HTTP: promClient, URL: p.Spec.Observability.Metrics.PrometheusURL}
	}
	worker := &investigation.Worker{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Namespace: cfg.operatorNamespace, Recorder: mgr.GetEventRecorder("takecare-operator"), Queue: queue,
		Executor:   &runs.Executor{Engine: a2aRuns, Role: "doc", Metrics: runMetrics},
		Tracer:     traces.Tracer("github.com/agaetis-it/takecare-agents/internal/controller/investigation"),
		EngineKind: kagent0103.Kind, EngineNamespace: cfg.engineNamespace, Phases: phases, Confidences: confidences,
		Accounting: investigation.Accounting{
			Usage: usageSource, ScrapeWait: cfg.usageScrapeWait,
			Poster: &mcp.Client{HTTP: mcpClient}, Duration: duration, UsageMetrics: usageMetrics,
		},
		// A new run waits for the agent's current rendering, read from the
		// kagent Agent the Doc controller already watches.
		Agents: agents,
	}
	if err := mgr.Add(worker); err != nil {
		return nil, fmt.Errorf("add the investigation worker: %w", err)
	}
	// The intake's admission, and the backstop that ends a Running record
	// the worker does not hold past its bound.
	if err := (&investigation.Reconciler{
		Client: mgr.GetClient(), Recorder: mgr.GetEventRecorder("takecare-operator"),
		Queue: queue, Phases: phases, Runs: worker, ScrapeWait: cfg.usageScrapeWait,
	}).SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("set up the investigation controller: %w", err)
	}
	// The Doc's rendering: its routes on the gateway, its agent in the
	// engine, and its agent card probed through the gateway.
	gatewayClient, err := httpclient.FromEnv(3 * time.Second).New()
	if err != nil {
		return nil, fmt.Errorf("gateway HTTP client: %w", err)
	}
	if err := (&takecaredoc.Reconciler{
		Client: mgr.GetClient(), Recorder: mgr.GetEventRecorder("takecare-operator"),
		OperatorNamespace: cfg.operatorNamespace, EngineNamespace: cfg.engineNamespace,
		Engine: agents,
		Models: &kagent0103.Models{Client: mgr.GetClient()},
		Probe:  takecaredoc.HTTPCardProbe(gatewayClient, a2aBib),
		MCP:    &mcp.Client{HTTP: mcpClient},
		Bib:    roleBib, BibEvents: docBib,
	}).SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("set up the Doc controller: %w", err)
	}
	// The Intendant (spec 10): its conditions, schedule and routes.
	surveyMetrics, err := intendant.NewSurveyMetrics(crmetrics.Registry)
	if err != nil {
		return nil, err
	}
	if err := (&intendant.Reconciler{
		Metrics: surveyMetrics,
		Client:  mgr.GetClient(), Reader: mgr.GetAPIReader(), Recorder: mgr.GetEventRecorder("takecare-operator"),
		OperatorNamespace: cfg.operatorNamespace, EngineNamespace: cfg.engineNamespace,
		AgentKinds: (&kagent0103.Agents{}).AgentTypes(),
		Agents:     agents, Models: &kagent0103.Models{Client: mgr.GetClient()},
		Quiet: intendant.DefaultQuiet, FirstPassWait: intendant.DefaultFirstPassWait,
		Bib: roleBib, BibEvents: keys.Subscribe(),
	}).SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("set up the Intendant controller: %w", err)
	}
	// Its surveys (spec 10 §4): queued as they come, run one per Intendant
	// at a time through its routes on the gateway.
	surveys := runs.NewQueue(16)
	surveyRunner := &intendant.Runner{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Queue: surveys,
		Caller: &mcp.Client{HTTP: gatewayClient, Bib: operatorBib}, Canary: &mcp.Client{HTTP: gatewayClient, Bib: operatorBib}, Metrics: surveyMetrics,
		Tracer: traces.Tracer("github.com/agaetis-it/takecare-agents/internal/controller/intendant"),
		// The agent pass (spec 10 §5), over the same A2A client as the Doc's.
		Runs: a2aRuns, EngineKind: kagent0103.Kind, EngineNamespace: cfg.engineNamespace, RunMetrics: runMetrics,
		OperatorNamespace: cfg.operatorNamespace,
		Usage:             usageSource, ScrapeWait: cfg.usageScrapeWait, UsageMetrics: usageMetrics,
		// The digest (spec 10 §6), posted as the Doc's diagnoses are.
		Poster: &mcp.Client{HTTP: mcpClient}, Recorder: mgr.GetEventRecorder("takecare-operator"),
		// The inventory (spec 10 §8) lists the engine's agents and attests
		// the Bib of TakeCare's own (spec 16 §17.1).
		AgentKinds: (&kagent0103.Agents{}).AgentTypes(), Bib: roleBib,
		// The pass waits for the agent's current rendering, read from the
		// kagent Agent the Intendant controller already watches.
		Agents: agents,
	}
	// The queuer ends a Running survey the runner does not hold at its
	// bound (spec 10 §5), with the runner's timeouts.
	if err := (&intendant.SurveyQueuer{Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Queue: surveys,
		Recorder: mgr.GetEventRecorder("takecare-operator"), Runs: surveyRunner, Metrics: surveyMetrics,
		PassTimeout: surveyRunner.PassTimeout, ScrapeWait: surveyRunner.ScrapeWait}).SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("set up the survey queue: %w", err)
	}
	if err := mgr.Add(surveyRunner); err != nil {
		return nil, fmt.Errorf("add the survey runner: %w", err)
	}
	if err := mgr.Add(&intendant.Sweeper{Client: mgr.GetClient(), Namespace: cfg.operatorNamespace}); err != nil {
		return nil, fmt.Errorf("add the survey sweeper: %w", err)
	}
	if err := setupKine(mgr, cfg, mcpClient, roleRuns{
		a2a: a2aRuns, metrics: runMetrics, usage: usageSource, counted: usageMetrics,
		tracer: traces.Tracer("github.com/agaetis-it/takecare-agents/internal/controller/kine"),
		bib:    roleBib, keys: keys, agents: agents,
	}); err != nil {
		return nil, err
	}
	// The Mécano, then the verdicts on the runs of the Doc, the Kiné and
	// the Mécano (ADR 0023), the approved list (spec 16 §8) and the
	// equipment list (spec 18).
	if err := errors.Join(setupMecano(mgr, cfg, mcpClient, gatewayClient, roleRuns{
		a2a: a2aRuns, metrics: runMetrics, usage: usageSource, counted: usageMetrics,
		tracer: traces.Tracer("github.com/agaetis-it/takecare-agents/internal/controller/mecano"),
		bib:    roleBib, keys: keys, agents: agents,
	}), setupVerdicts(mgr, cfg, traces.Tracer("github.com/agaetis-it/takecare-agents/internal/controller/verdict")),
		setupApprovedList(mgr), setupEquipmentList(mgr, cfg), setupCoach(mgr, cfg, mcpClient, gatewayClient, roleRuns{
			a2a: a2aRuns, metrics: runMetrics, usage: usageSource, counted: usageMetrics,
			tracer: traces.Tracer("github.com/agaetis-it/takecare-agents/internal/controller/coach"),
			bib:    roleBib, keys: keys, agents: agents,
		}), setupGuide(mgr, cfg, mcpClient, roleRuns{
			a2a: a2aRuns, metrics: runMetrics,
			tracer: traces.Tracer("github.com/agaetis-it/takecare-agents/internal/controller/guide"),
			bib:    roleBib, keys: keys, agents: agents,
		})); err != nil {
		return nil, err
	}
	caBundle, err := parseCABundle(cfg.caBundle)
	if err != nil {
		return nil, err
	}
	connectorReconciler := &connector.Reconciler{
		Client:            mgr.GetClient(),
		Recorder:          mgr.GetEventRecorder("takecare-operator"),
		OperatorNamespace: cfg.operatorNamespace,
		MCP:               &mcp.Client{HTTP: mcpClient},
		HTTP:              mcpClient,
		CABundle:          caBundle,
		AlertsTokenSecret: cfg.alertsTokenSecret,
	}
	if err := connectorReconciler.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("set up the connector controller: %w", err)
	}
	// The demo's scenery (spec 03), read outside the cache: its namespaces
	// are not the operator's.
	if cfg.demo {
		if err := (&demo.Reconciler{
			Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Recorder: mgr.GetEventRecorder("takecare-operator"),
			AppImage: cfg.demoAppImage, Rules: demo.PrometheusRules(promClient),
		}).SetupWithManager(mgr); err != nil {
			return nil, fmt.Errorf("set up the demo controller: %w", err)
		}
	}
	return traces, nil
}

// newScheme registers every API group the operator reads or writes.
func newScheme() (*runtime.Scheme, error) {
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("register client-go types: %w", err)
	}
	if err := takecarev1alpha1.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("register takecare types: %w", err)
	}
	// CRD metadata, watched by the connector controller (the kubernetes
	// add-on caches its API discovery: a new CRD must be probed).
	if err := apiextensionsv1.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("register apiextensions types: %w", err)
	}
	return scheme, nil
}

// managerOptions translates the command-line configuration into manager options.
//
// The cache is scoped per kind to the namespaces the operator's Roles cover,
// and Secrets are read by name, never cached (package cachescope, shared
// with the envtest managers).
func managerOptions(cfg config, scheme *runtime.Scheme) ctrl.Options {
	var tlsOpts []func(*tls.Config)
	if !cfg.enableHTTP2 {
		tlsOpts = append(tlsOpts, func(c *tls.Config) { c.NextProtos = []string{"http/1.1"} })
	}
	metrics := metricsserver.Options{
		BindAddress:   cfg.metricsAddr,
		SecureServing: cfg.secureMetrics,
		TLSOpts:       tlsOpts,
	}
	if cfg.secureMetrics {
		metrics.FilterProvider = filters.WithAuthenticationAndAuthorization
	}
	return ctrl.Options{
		Scheme:                 scheme,
		Cache:                  cachescope.Options(cfg.operatorNamespace, cfg.engineNamespace, platform.OperatorNamespaceKinds()),
		Client:                 cachescope.ClientOptions(),
		Metrics:                metrics,
		HealthProbeBindAddress: cfg.probeAddr,
		LeaderElection:         cfg.leaderElection,
		LeaderElectionID:       leaderElectionID,
	}
}

// runGatewayAPICRDs installs the embedded Gateway API CRDs and exits. It runs
// in a Helm hook job, before the charts that need them.
func runGatewayAPICRDs(args []string) error {
	fs := flag.NewFlagSet("gateway-api-crds", flag.ContinueOnError)
	mode := fs.String("mode", string(gatewayapi.ModeAuto),
		"What to do when Gateway API CRDs already exist: auto (install missing, keep newer, fail on older), always (take over), never.")
	zapOpts := zap.Options{}
	zapOpts.BindFlags(fs)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("parse flags: %w", err)
	}
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&zapOpts)))
	m, err := gatewayapi.ParseMode(*mode)
	if err != nil {
		return err
	}
	scheme := runtime.NewScheme()
	if err := apiextensionsv1.AddToScheme(scheme); err != nil {
		return fmt.Errorf("register apiextensions types: %w", err)
	}
	restConfig, err := ctrl.GetConfig()
	if err != nil {
		return fmt.Errorf("load kubeconfig: %w", err)
	}
	c, err := client.New(restConfig, client.Options{Scheme: scheme})
	if err != nil {
		return fmt.Errorf("create client: %w", err)
	}
	ctx := ctrl.SetupSignalHandler()
	return gatewayapi.Install(log.IntoContext(ctx, ctrl.Log.WithName("gateway-api-crds")), c, m)
}

// alertServer serves the Alertmanager webhook on every replica (creating a
// record is idempotent; the run happens on the leader).
type alertServer struct {
	addr    string
	handler http.Handler
	// pattern is the mux's pattern, /v1/alerts when empty; name says
	// what failed.
	pattern, name string
	// limits are the server's, httpserve.Intake when zero.
	limits httpserve.Limits
}

// NeedLeaderElection keeps the webhook on every replica.
func (*alertServer) NeedLeaderElection() bool { return false }

// Start serves until ctx ends.
func (s *alertServer) Start(ctx context.Context) error {
	if s.addr == "" || s.addr == "0" {
		return nil
	}
	mux := http.NewServeMux()
	pattern, name := s.pattern, s.name
	if pattern == "" {
		pattern, name = "/v1/alerts", "alert intake"
	}
	mux.Handle(pattern, s.handler)
	limits := s.limits
	if limits == (httpserve.Limits{}) {
		limits = httpserve.Intake
	}
	srv := httpserve.New(s.addr, mux, limits)
	errs := make(chan error, 1)
	go func() { errs <- srv.ListenAndServe() }()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errs:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("%s: %w", name, err)
	}
}

// parseCABundle reads --ca-bundle: Kind/name/key, Kind ConfigMap or Secret.
func parseCABundle(v string) (connector.CARef, error) {
	if v == "" {
		return connector.CARef{}, nil
	}
	parts := strings.Split(v, "/")
	if len(parts) != 3 || (parts[0] != "ConfigMap" && parts[0] != "Secret") || parts[1] == "" || parts[2] == "" {
		return connector.CARef{}, fmt.Errorf("--ca-bundle %q: want ConfigMap/<name>/<key> or Secret/<name>/<key>", v)
	}
	return connector.CARef{Kind: parts[0], Name: parts[1], Key: parts[2]}, nil
}
