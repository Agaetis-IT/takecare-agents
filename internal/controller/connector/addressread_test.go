// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

const ipv6Host = "fd00::1"

// takenAddresses are addresses, and how the gateway is told each.
var takenAddresses = map[string]address{
	urlHTTPS:                              {urlHost, 443, addonPath, true},
	"http://mcp.example.com":              {urlHost, 80, "/", false},
	"https://mcp.example.com:8443/a/b/":   {urlHost, 8443, "/a/b/", true},
	"http://my_server.apps.svc:8080/mcp":  {"my_server.apps.svc", 8080, addonPath, false},
	"http://10.0.0.1:8080/mcp":            {"10.0.0.1", 8080, addonPath, false},
	"https://[fd00::1]:8443/mcp":          {ipv6Host, 8443, addonPath, true},
	"https://[fd00::1]/mcp":               {ipv6Host, 443, addonPath, true},
	"https://mcp.example.com/a%2Fb/mcp":   {urlHost, 443, "/a%2Fb/mcp", true},
	"https://mcp.example.com/a%20b":       {urlHost, 443, "/a%20b", true},
	"https://mcp.example.com/a:b@c/mcp":   {urlHost, 443, "/a:b@c/mcp", true},
	"https://mcp.example.com/%C3%A9t/mcp": {urlHost, 443, "/%C3%A9t/mcp", true},
	"https://mcp.example.com/ét/mcp":      {urlHost, 443, "/%C3%A9t/mcp", true},
	"https://MCP.Example.com/Mcp":         {urlHost, 443, "/Mcp", true},
	"https://mcp.example.com./mcp":        {urlHost + ".", 443, addonPath, true},
	"http://MCP.example.com.:8080/mcp":    {urlHost + ".", 8080, addonPath, false},
	"https://mcp.example.com:443/mcp":     {urlHost, 443, addonPath, true},
	"https://[FD00::1]/mcp":               {ipv6Host, 443, addonPath, true},
}

// refusedAddresses each hold TOKEN where nothing may repeat it, or a host or
// a port that is not valid.
var refusedAddresses = map[string]string{ //nolint:gosec // the word TOKEN, no credential
	"a user":                    "https://TOKEN@mcp.example.com/mcp",
	"a user and a password":     "https://someone:TOKEN@mcp.example.com:8443/mcp",
	"an empty user":             "https://@mcp.example.com/mcp",
	"a query":                   "https://mcp.example.com/mcp?key=TOKEN",
	"a query and no path":       "https://mcp.example.com?key=TOKEN",
	"an empty query":            "https://mcp.example.com/mcp?",
	"a fragment":                "https://mcp.example.com/mcp#TOKEN",
	"an empty fragment":         "https://mcp.example.com/mcp#",
	"no host":                   "https:///TOKEN",
	"a port and no host":        "https://:8443/mcp",
	"a port that is a word":     "https://mcp.example.com:TOKEN/mcp",
	"port 0":                    "https://mcp.example.com:0/mcp",
	"a port past the last":      "https://mcp.example.com:65536/mcp",
	"an empty port":             "https://mcp.example.com:/mcp",
	"an IPv6 host, no brackets": "https://fd00::1/mcp",
	"an IPv6 host with a zone":  "https://[fe80::1%25eth0]/mcp",
	"an IPv4 host in brackets":  "https://[10.0.0.1]/mcp",
	"a short IPv4 host":         "http://127.1/mcp",
	"a host that is a number":   "http://2130706433/mcp",
	"a hexadecimal host":        "http://0x7f.0x1/mcp",
	"an IPv4 host and a dot":    "http://10.0.0.1./mcp",
	"two final dots":            "https://mcp.example.com../mcp",
	"a letter that lowers to k": "https://\u212aube.example.com/mcp",
	"an empty label":            "https://mcp..example.com/mcp",
	"a host of dots":            "https://../mcp",
	"a label ending in a dash":  "https://mcp-.example.com/mcp",
	"a label too long":          "https://" + strings.Repeat("a", 64) + ".example.com/mcp",
	"a name too long":           "https://" + strings.Repeat("abcdefg.", 32) + "com/mcp",
	"a host in full width":      "https://ｍcp.example.com/mcp",
	"a host escaped":            "https://mcp%2Eexample.com/mcp",
	"a backslash in the host":   `https://mcp.example.com\TOKEN/mcp`,
	"a broken escape":           "https://mcp.example.com/%zzTOKEN",
}

// The gateway is told the host, the port and the path that the operator's own
// HTTP client asks for; the host is the declared one, in lower case, with its
// final dot if any, which the name TLS compares has not.
func TestParseAddress(t *testing.T) {
	for raw, want := range takenAddresses {
		got, ok := parseAddress(raw)
		if diff := cmp.Diff(want, got, cmp.AllowUnexported(address{})); !ok || diff != "" {
			t.Errorf("%s: taken %t (-want +got):\n%s", raw, ok, diff)
		}
		if again, ok := parseAddress(got.url()); !ok || again != got {
			t.Errorf("%s: the operator calls %s, read as %+v", raw, got.url(), again)
		}
		declared, err := url.Parse(raw)
		if err != nil || declared.RequestURI() != got.path || strings.ToLower(declared.Hostname()) != got.host {
			t.Errorf("%s: read as %+v, %v", raw, got, err)
		}
		if name := got.serverName(); name != strings.TrimSuffix(want.host, ".") {
			t.Errorf("%s: TLS compares %q", raw, name)
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, got.url(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if req.URL.Hostname() != got.host || req.URL.RequestURI() != got.path {
			t.Errorf("%s: the operator asks %s for %s, the gateway %s for %s", raw, req.URL.Hostname(), req.URL.RequestURI(), got.host, got.path)
		}
	}
	for name, raw := range refusedAddresses {
		if got, ok := parseAddress(raw); ok {
			t.Errorf("%s: %s taken as %+v", name, raw, got)
		}
	}
}

// counted counts the sessions opened on a connector's server.
type counted struct {
	sessions
	lists int
}

func (c *counted) ListTools(ctx context.Context, ep mcp.Endpoint) ([]mcp.Tool, error) {
	c.lists++
	return c.sessions.ListTools(ctx, ep)
}

// backendOf is the connector's gateway backend, nil without one.
func (f *refusing) backendOf(t *testing.T, name string) *unstructured.Unstructured {
	t.Helper()
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(backendGVK)
	err := f.Get(t.Context(), client.ObjectKey{Namespace: operatorNS, Name: "mcp-" + name}, obj)
	if client.IgnoreNotFound(err) != nil {
		t.Fatal(err)
	}
	if err != nil {
		return nil
	}
	return obj
}

// A connector that worked and now holds a refused address loses its backend
// and its accepted tool set, its server is not called, and nothing repeats
// the address.
func TestARefusedAddress(t *testing.T) {
	for name, raw := range refusedAddresses {
		t.Run(name, func(t *testing.T) {
			conn := &v1alpha1.TakeCareConnector{Name: connTickets, Namespace: operatorNS, UID: "first", Generation: 1, Spec: metricsSpec()}
			f := newRefusing(t, conn)
			rec := kevents.NewFakeRecorder(16)
			r := &Reconciler{Client: f, Recorder: rec, OperatorNamespace: operatorNS}
			_, c := f.round(t, r, conn, "Lists tickets.")
			if c.Status.ToolsDigest == "" || f.backendOf(t, connTickets) == nil {
				t.Fatalf("the first round: %+v", c.Status)
			}
			c.Spec.MCP.URL = raw
			if err := f.Update(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			lister := &counted{}
			r.MCP = lister
			if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(conn)}); err != nil {
				t.Fatal(err)
			}
			if err := f.Get(t.Context(), client.ObjectKeyFromObject(conn), c); err != nil {
				t.Fatal(err)
			}
			if lister.lists != 0 {
				t.Errorf("the server was called %d times", lister.lists)
			}
			if f.backendOf(t, connTickets) != nil {
				t.Error("the backend is kept")
			}
			if c.Status.ToolsDigest != "" {
				t.Errorf("the last tool set stands: %s", c.Status.ToolsDigest)
			}
			for kind, want := range map[string]string{v1alpha1.ConditionReachable: addressNotValid, ConditionBackendAccepted: "no backend: " + addressNotValid} {
				if cond := meta.FindStatusCondition(c.Status.Conditions, kind); cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != ReasonAddressNotValid || cond.Message != want {
					t.Errorf("%s: %+v", kind, cond)
				}
			}
			if said := fmt.Sprintf("%+v", c.Status); strings.Contains(said, "TOKEN") {
				t.Errorf("the status repeats the address: %s", said)
			}
		})
	}
}

// The operator calls a server at the address the gateway is given, in
// discovery and outside it, a final dot included; the names TLS sends and
// compares have none.
func TestTheOperatorCallsTheGatewaysAddress(t *testing.T) {
	const declared, want = "https://MCP.Example.com./mcp", "https://" + urlHost + "./mcp"
	conn := reportConnector("one")
	conn.Spec.MCP = v1alpha1.MCPSpec{URL: declared}
	if ep, err := ReportEndpoint(t.Context(), fakeReader(t), conn); err != nil || ep.URL != want {
		t.Errorf("a report goes to %q, %v", ep.URL, err)
	}
	r := &Reconciler{Client: fakeReader(t), OperatorNamespace: operatorNS}
	if ep, err := r.endpoint(t.Context(), conn, &status{}); err != nil || ep == nil || ep.URL != want {
		t.Errorf("discovery goes to %+v, %v", ep, err)
	}
	at, ok := r.addressOf(conn)
	if !ok || at.host != urlHost+"." {
		t.Errorf("the gateway goes to %+v", at)
	}
	if diff := cmp.Diff(map[string]any{fieldTLS: tlsTo()}, r.urlPolicies(conn, at)); diff != "" {
		t.Errorf("a url connector's policies (-want +got):\n%s", diff)
	}
	conn.Spec.Cluster = &v1alpha1.ClusterSpec{}
	if got := backendTLS(conn, at); got["sni"] != urlHost || cmp.Diff([]any{urlHost}, got["verifySubjectAltNames"]) != "" {
		t.Errorf("a cluster connector's TLS: %v", got)
	}
}

// The operator's own calls outside discovery refuse the same addresses.
func TestARefusedAddressIsNotCalled(t *testing.T) {
	for name, raw := range refusedAddresses {
		conn := reportConnector("one")
		conn.Spec.MCP = v1alpha1.MCPSpec{URL: raw}
		ep, err := ReportEndpoint(t.Context(), fakeReader(t), conn)
		if err == nil || ep.URL != "" || !strings.HasSuffix(err.Error(), addressNotValid) {
			t.Errorf("%s: endpoint %q, %v", name, ep.URL, err)
		}
	}
}

// A backend holds an IPv6 host without its brackets, and no server name to
// send; a cluster's still has the name to verify.
func TestAnIPv6Backend(t *testing.T) {
	at, ok := parseAddress("https://[fd00::1]:8443/a%2Fb")
	if !ok {
		t.Fatal("refused")
	}
	conn := &v1alpha1.TakeCareConnector{}
	if diff := cmp.Diff(map[string]any{fieldTLS: map[string]any{}}, (&Reconciler{}).urlPolicies(conn, at)); diff != "" {
		t.Errorf("a url connector's policies (-want +got):\n%s", diff)
	}
	conn.Spec.Cluster = &v1alpha1.ClusterSpec{}
	got := backendTLS(conn, at)
	if _, sent := got["sni"]; sent || cmp.Diff([]any{ipv6Host}, got["verifySubjectAltNames"]) != "" {
		t.Errorf("a cluster connector's TLS: %v", got)
	}
}
