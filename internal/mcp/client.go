// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package mcp is the operator's MCP client (ADR 0008, spec 05): it lists a
// connector's tools to classify them, and calls a tool only where the product
// needs the operator to act: publishing through a report connector, the
// read probe that tells whether the kubernetes add-on sees a resource kind,
// the Map's entry tool, and the Intendant's import (spec 10 §4), which lists
// the ground through a cluster connector's read tools.
//
// The operator reaches the servers directly (the NetworkPolicies admit it
// next to the gateway); agents only ever reach them through the gateway's
// per-role routes. That makes this client the one place where the operator
// could run a customer's tool: Call refuses anything outside the cases
// above, whatever the caller asks.
package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/usage"
)

// ErrCallForbidden is returned by Call for a tool the operator must never run.
var ErrCallForbidden = errors.New("the operator does not call this tool")

// ProbeTool is the one read tool the operator calls on a cluster add-on of
// its own: it lists a resource kind to check that the server's API discovery
// knows it, which decides whether the add-on is restarted. A customer's
// server is never probed: a tool of that name there is unknown, and its
// server would not be restarted anyway.
const ProbeTool = "resources_list"

// MapEntryTool is the Map server's tool the operator calls to cover a
// role's scope.entities (ADR 0014 §1, spec 08 §7), on any map connector,
// an add-on or a customer's server, when discovery classed it read.
const MapEntryTool = "entry"

// PostTool is the report connector's tool the operator publishes with
// (reportslack.ToolName).
const PostTool = "post_message"

// MapListTool is the Map server's tool that lists the Map's entries (key,
// type, status) at a date: the Intendant's survey reads the Map's index
// with it, then each entry with MapEntryTool (spec 10 §4).
const MapListTool = "map_at"

// DiscoveryTools are the kubernetes add-on's tools the Intendant's import
// calls on a cluster connector (spec 10 §4): the namespaces, and a resource
// kind's objects. The import lists; it never gets an object, whose spec may
// carry values.
var DiscoveryTools = []string{"namespaces_list", ProbeTool}

// RulesTool is the metrics add-on's tool that lists the rules Prometheus
// has loaded (mcp-prometheus get_rules). The import calls it on a metrics
// connector for the alerting rules only, never the firing alerts, which
// carry label values: rulesArgsAllowed admits nothing else.
const RulesTool = "get_rules"

// maxRuleNames bounds the rule_name list of one get_rules call.
const maxRuleNames = 100

// MaxRuleGroups bounds the rule_group list of one get_rules call.
const MaxRuleGroups = 8

// alertName is an alert's name as a Map's alertedBy names it
// (api/map/entry.schema.json).
var alertName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

// AlertNameAllowed says whether a Map entry may name this alert, and so
// whether the import may ask get_rules for it by name.
func AlertNameAllowed(name string) bool {
	return alertName.MatchString(name)
}

// ruleGroup is a rule group's name as the import may ask for it: 1 to 128
// letters, digits, "_", ".", ":" and "-", starting with a letter or digit.
// Prometheus allows any name; one outside this shape is not read, so that
// no value of rule_group can carry a URL, a PromQL expression or another
// argument (spec 10 §8). The gateway's rule on the metrics route has the
// same pattern.
var ruleGroup = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)

// RuleGroupAllowed says whether the import may ask get_rules for this rule
// group by name.
func RuleGroupAllowed(name string) bool {
	return ruleGroup.MatchString(name)
}

// ProtocolRevision is the MCP revision the operator declares to every
// server (https://modelcontextprotocol.io/specification/versioning): the
// last one with the initialize handshake, which every server TakeCare pins
// serves (the Map, report and corpus servers and kubernetes-mcp-server
// v0.0.67 on go-sdk v1.8.0, mcp-prometheus 0.17.0 on mcp-go v1.10.0, and
// agentgateway v1.6.0 on the canary's path). Left empty, go-sdk would
// declare its own latest (2026-07-28 at v1.8.0, the stateless revision)
// and fall back to a revision of its choice, so that an SDK bump would
// change the protocol spoken to every server. A server on an older
// revision answers with its own, which the client accepts when go-sdk
// knows it.
//
// Known limit: each call opens its own session, so it pays the handshake
// every time: initialize, the initialized notification, then the call
// (three requests, a fourth to close on a stateful server). Calls are rare
// (discovery, a publication, a survey's import), so sessions are not reused
// per endpoint.
const ProtocolRevision = "2025-11-25"

// Endpoint is a connector's server as the operator reaches it.
type Endpoint struct {
	// URL of the MCP endpoint (Streamable HTTP).
	URL string
	// Headers sent with every request (for example an Authorization header
	// taken from a Secret).
	Headers http.Header
	// Types of the connector, which decide what the operator may call.
	Types []v1alpha1.ConnectorType
	// Addon is true for a server TakeCare ships (spec.mcp.addon), never for
	// a customer's url.
	Addon bool
	// ReadTools are the tools discovery classed read on this endpoint: the
	// probe is called only when it is one of them.
	ReadTools map[string]bool
	// StateTools are the tools discovery classed read and did not mark
	// content: the import calls a discovery tool only when it is one of
	// them. Empty unless the caller fills it.
	StateTools map[string]bool
	// HTTP, when set, replaces the client's for this endpoint: a remote
	// cluster's client certificate (ADR 0016).
	HTTP *http.Client
	// Collector marks the Mécano collector's endpoint (spec 12 §4), set
	// only by its runner: Allowed then admits the collector's shapes and
	// nothing else (collectorAllowed). Namespaces are the Mécano's scope
	// on that cluster, the only ones a cluster call may name.
	Collector  bool
	Namespaces []string
	// Pisteur marks the Pisteur collector's endpoint (spec 17 §5.3), set
	// only by its controller: Allowed then admits its shapes and nothing
	// else (pisteurAllowed), in Namespaces for a namespaced kind.
	Pisteur bool
	// Coach marks the Coach collector's endpoint on a cluster connector
	// (spec 19 §4.1), set only by its runner: Allowed then admits its
	// shapes and nothing else (coachAllowed), in Namespaces.
	Coach bool
	// CoachQueries makes a Coach endpoint its metrics route's: Allowed then
	// admits the calls of that rule, the route's own, and nothing else. No
	// other endpoint admits the query tool.
	CoachQueries CallRule
	// CoachNodePools lets a Coach endpoint on a cluster connector read
	// Karpenter's NodePools too, which have no namespace. Set only when the
	// connector says spec.kubernetes.readNodePools.
	CoachNodePools bool
	// Bib marks an endpoint on one of the Intendant's, the Mécano's or the
	// Coach's MCP routes whose Bib policy is in force (ADR 0030, decision
	// 5): every request to it carries the operator's own token
	// (Client.Bib), read at that request. Set only by those three roles'
	// runners, never on a connector's own server.
	Bib bool
}

// Tool is a discovered tool: the fields go-sdk decodes that its tool-set
// digest pins (ADR 0029, spec 18 §3.2), and what its annotations say.
// icons and _meta, display and transport data, are not kept.
type Tool struct {
	Name        string
	Title       string
	Description string
	// InputSchema and OutputSchema are the schemas as go-sdk decodes them
	// (map[string]any); nil when absent.
	InputSchema  any
	OutputSchema any
	// Annotations are the keys of go-sdk's ToolAnnotations; nil when the
	// server sent none.
	Annotations *sdk.ToolAnnotations
	// Annotated is false when the server sent no annotations at all: such a
	// tool is classed act (spec 05).
	Annotated    bool
	ReadOnlyHint bool
}

// FromSDK keeps of a tool go-sdk decoded what Tool holds.
func FromSDK(t *sdk.Tool) Tool {
	tool := Tool{Name: t.Name, Title: t.Title, Description: t.Description, InputSchema: t.InputSchema, OutputSchema: t.OutputSchema}
	if t.Annotations != nil {
		a := *t.Annotations
		tool.Annotations, tool.Annotated, tool.ReadOnlyHint = &a, true, a.ReadOnlyHint
	}
	return tool
}

// Client talks to MCP servers over Streamable HTTP with the operator's
// outbound HTTP client (CA bundle, proxy, timeout).
type Client struct {
	HTTP *http.Client
	// Bib sets the operator's own token on each request to a Bib endpoint
	// (bib.TokenSource). Without it, a Bib endpoint is never called.
	Bib Authorizer
	// Timeout bounds one ListTools, every page included, and a Call or a
	// canary whose caller set no deadline (defaultTimeout when zero).
	Timeout time.Duration
}

// Authorizer returns a copy of a request carrying the operator's token,
// read for that request (bib.TokenSource).
type Authorizer interface {
	Authorize(req *http.Request) (*http.Request, error)
}

// errNoBib is returned for a Bib endpoint when the client has no token
// source.
var errNoBib = errors.New("the operator's Bib token source is not set")

// Bounds of one ListTools (spec 05, discovery): MCP lets a server give one
// more page for ever, or never end a page. A decoded schema takes up to some
// 170 times its bytes, and a discovery round reads two lists, one after the
// other; the status holds an entry for each tool, under etcd's request limit.
const (
	maxListBody    = 512 << 10
	maxListPages   = 100
	maxTools       = 512
	maxToolName    = 128
	defaultTimeout = time.Minute
)

// A list past its bounds ends with one of these: cut short, it would be
// taken for the server's tool set.
var (
	errListPages = fmt.Errorf("the tool list is past %d pages", maxListPages)
	errListTools = fmt.Errorf("the tool list is past %d tools", maxTools)
	errToolName  = fmt.Errorf("a tool's name is past %d bytes", maxToolName)
)

// ListTools returns every tool the server advertises, every page followed,
// sorted by name, or an error past one of the bounds above or Timeout: a
// part of the list is never returned. A name the server sends twice is
// returned twice: the tool-set digest refuses it (spec 18 §3.2).
func (c *Client) ListTools(ctx context.Context, ep Endpoint) ([]Tool, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	ctx, ep, done := c.bounded(ctx, ep, maxListBody)
	defer done()
	session, status, err := c.connect(ctx, ep)
	if err != nil {
		return nil, err
	}
	defer session.Close() //nolint:errcheck // a failed close of a finished session changes nothing
	var tools []Tool
	var cursor string
	for page := 1; ; page++ {
		if page > maxListPages {
			return nil, fmt.Errorf("tools/list%s: %w", usage.At(ep.URL), errListPages)
		}
		res, err := session.ListTools(ctx, &sdk.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, callFailed(ctx, "tools/list", ep, int(status.Load()), err)
		}
		if len(tools)+len(res.Tools) > maxTools {
			return nil, fmt.Errorf("tools/list%s: %w", usage.At(ep.URL), errListTools)
		}
		for _, t := range res.Tools {
			if len(t.Name) > maxToolName {
				return nil, fmt.Errorf("tools/list%s: %w", usage.At(ep.URL), errToolName)
			}
			tools = append(tools, FromSDK(t))
		}
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	slices.SortFunc(tools, func(a, b Tool) int { return strings.Compare(a.Name, b.Name) })
	return tools, nil
}

// Allowed says whether the operator may call a tool with these arguments on
// this endpoint: any tool of a report connector (the operator publishes, the
// model never does), the entry and list tools of a map connector or the probe tool of
// a cluster add-on of TakeCare's, each when discovery classed it read, a
// discovery tool of a cluster connector, or the rules tool of a metrics
// connector with the arguments rulesArgsAllowed admits, each when discovery
// classed it read and not content; nothing else, whatever the caller asks.
//
// A collector endpoint (Collector) admits the Mécano collector's shapes
// and nothing else.
func (ep Endpoint) Allowed(tool string, args map[string]any) bool {
	if ep.Collector {
		return ep.collectorAllowed(tool, args)
	}
	if ep.Pisteur {
		return ep.pisteurAllowed(tool, args)
	}
	if ep.Coach {
		return ep.coachAllowed(tool, args)
	}
	if slices.Contains(ep.Types, v1alpha1.ConnectorReport) {
		return true
	}
	if slices.Contains(ep.Types, v1alpha1.ConnectorMap) && (tool == MapEntryTool || tool == MapListTool) && ep.ReadTools[tool] {
		return true
	}
	cluster := slices.Contains(ep.Types, v1alpha1.ConnectorCluster)
	if cluster && slices.Contains(DiscoveryTools, tool) && ep.StateTools[tool] {
		return true
	}
	if slices.Contains(ep.Types, v1alpha1.ConnectorMetrics) && tool == RulesTool && ep.StateTools[tool] {
		return rulesArgsAllowed(args)
	}
	return ep.Addon && cluster && tool == ProbeTool && ep.ReadTools[tool]
}

// rulesArgsAllowed admits get_rules with type "alert", exclude_alerts true
// and, optionally, rule_name: 1 to maxRuleNames alert names, and rule_group:
// 1 to MaxRuleGroups group names of the shape RuleGroupAllowed admits. Every other
// argument is refused, prometheus_url and org_id above all: they would point
// the server at another Prometheus or tenant.
func rulesArgsAllowed(args map[string]any) bool {
	if args["type"] != "alert" || args["exclude_alerts"] != true {
		return false
	}
	for k, v := range args {
		switch k {
		case "type", "exclude_alerts":
		case "rule_name":
			if !listAllowed(v, maxRuleNames, alertName.MatchString) {
				return false
			}
		case "rule_group":
			if !listAllowed(v, MaxRuleGroups, RuleGroupAllowed) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// listAllowed says whether v is a list of 1 to max strings, each of which
// ok admits.
func listAllowed(v any, limit int, ok func(string) bool) bool {
	var items []string
	switch l := v.(type) {
	case []string:
		items = l
	case []any:
		for _, x := range l {
			s, isString := x.(string)
			if !isString {
				return false
			}
			items = append(items, s)
		}
	default:
		return false
	}
	if len(items) == 0 || len(items) > limit {
		return false
	}
	for _, s := range items {
		if !ok(s) {
			return false
		}
	}
	return true
}

// Result is a tool call's outcome.
type Result struct {
	// IsError is the server's verdict: the tool ran and reported a failure.
	IsError bool
	// Text is the concatenated text content.
	Text string
	// Texts is how many text contents Text holds: an empty text the server
	// sent is not an answer without one.
	Texts int
	// Structured is the call's structuredContent, as the server sent it.
	// The Intendant's import reads it, and report.Post a failed post's
	// outcome (retryable or not, Retry-After); map calls ignore it.
	Structured json.RawMessage
}

// timeout is Timeout or its default.
func (c *Client) timeout() time.Duration { return cmp.Or(max(c.Timeout, 0), defaultTimeout) }

// Call runs a tool, if Allowed permits it, within the bounds of one call
// (boundedCall).
func (c *Client) Call(ctx context.Context, ep Endpoint, tool string, args map[string]any) (Result, error) {
	if !ep.Allowed(tool, args) {
		return Result{}, fmt.Errorf("%w: %s on a connector of types %v", ErrCallForbidden, tool, ep.Types)
	}
	ctx, ep, done := c.boundedCall(ctx, ep, callBody(tool, args))
	defer done()
	session, status, err := c.connect(ctx, ep)
	if err != nil {
		return Result{}, err
	}
	defer session.Close() //nolint:errcheck // see ListTools
	res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return Result{}, callFailed(ctx, "tools/call "+tool, ep, int(status.Load()), err)
	}
	out := Result{IsError: res.IsError}
	var parts []string
	for _, content := range res.Content {
		if text, ok := content.(*sdk.TextContent); ok {
			parts = append(parts, text.Text)
		}
	}
	out.Text, out.Texts = strings.Join(parts, "\n"), len(parts)
	if res.StructuredContent != nil {
		if out.Structured, err = json.Marshal(res.StructuredContent); err != nil {
			return Result{}, fmt.Errorf("tools/call %s%s: structured content: %w", tool, usage.At(ep.URL), err)
		}
	}
	return out, nil
}

// connect opens a session, and gives the HTTP status of its last response.
func (c *Client) connect(ctx context.Context, ep Endpoint) (*sdk.ClientSession, *atomic.Int64, error) {
	httpClient := c.HTTP
	if ep.HTTP != nil {
		httpClient = ep.HTTP
	}
	status := new(atomic.Int64)
	httpClient = withStatus(noRedirect(httpClient), status)
	if len(ep.Headers) > 0 {
		httpClient = withHeaders(httpClient, ep.Headers)
	}
	if ep.Bib {
		if c.Bib == nil {
			return nil, nil, callFailed(ctx, "connect", ep, 0, tokenError{errNoBib})
		}
		httpClient = withBib(httpClient, c.Bib)
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "takecare-operator", Version: "1"}, nil)
	// No standalone stream: the operator uses no server notification, the
	// stream is optional in MCP, and go-sdk opens it inside Connect, detached
	// from ctx: a server that never answers that GET would hold the call past
	// every bound (go-sdk v1.9.1, mcp/streamable.go).
	session, err := client.Connect(ctx, &sdk.StreamableClientTransport{Endpoint: ep.URL, HTTPClient: httpClient, DisableStandaloneSSE: true},
		&sdk.ClientSessionOptions{ProtocolVersion: ProtocolRevision})
	if err != nil {
		return nil, nil, callFailed(ctx, "connect", ep, int(status.Load()), err)
	}
	return session, status, nil
}

// noRedirect copies the client so that it follows no redirect: the
// endpoint's headers, a Secret's included, are added by a RoundTripper on
// every request, so a followed redirect would carry them to the next host.
// One rule, no exception: a same-host redirect is not followed either. A
// redirect then fails the call with its status.
func noRedirect(c *http.Client) *http.Client {
	copied := *c
	copied.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &copied
}

// withHeaders wraps the client so that every request carries the headers.
func withHeaders(c *http.Client, headers http.Header) *http.Client {
	wrapped := *c
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	wrapped.Transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		for k, vs := range headers {
			for _, v := range vs {
				r.Header.Set(k, v)
			}
		}
		return base.RoundTrip(r)
	})
	return &wrapped
}

// withBib wraps the client so that every request, the session's GET and
// DELETE included, carries the operator's token, read for that request;
// a request whose token cannot be read is not sent. The redirect rule
// above applies: the header never follows a redirect.
func withBib(c *http.Client, bib Authorizer) *http.Client {
	wrapped := *c
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	wrapped.Transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		authorized, err := bib.Authorize(r)
		if err != nil {
			if r.Body != nil {
				_ = r.Body.Close() // RoundTrip closes the body, even on error
			}
			return nil, tokenError{err}
		}
		return base.RoundTrip(authorized)
	})
	return &wrapped
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
