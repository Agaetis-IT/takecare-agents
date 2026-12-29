// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

const (
	testNS   = "shop"
	testName = "api"
)

// object writes an object of a kind as the server's structured answer.
func object(t *testing.T, kind [2]string, body string) json.RawMessage {
	t.Helper()
	raw, err := yaml.YAMLToJSON(fmt.Appendf(nil, "apiVersion: %s\nkind: %s\nmetadata: {name: %s, namespace: %s}\n%s", kind[0], kind[1], testName, testNS, body))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestParseObject is the table of spec 19 §4.1's strict parsing: a field
// it does not know is ignored, a kept one it cannot read refuses the
// object.
func TestParseObject(t *testing.T) {
	const (
		ref    = "scaleTargetRef: {apiVersion: apps/v1, kind: Deployment, name: api}, maxReplicas: 3"
		cpu    = "{name: cpu, target: {type: Utilization, averageUtilization: 70}}"
		limits = "spec: {limits: [{type: Container, "
		target = "targetRef: {apiVersion: apps/v1, kind: Deployment, name: api}"
	)
	for _, tc := range []struct {
		name string
		kind [2]string
		body string
		ok   bool
	}{
		{"a Deployment", kindDeployment, "spec: {template: {spec: {containers: [{name: app}]}}}", true},
		{"a field Kubernetes adds", kindDeployment, "spec: {tomorrow: {a: 1}, template: {spec: {containers: [{name: app, later: [1]}]}}}", true},
		{"no container", kindDeployment, "spec: {template: {spec: {}}}", false},
		{"a container without a name", kindDeployment, "spec: {template: {spec: {containers: [{image: x}]}}}", false},
		{"a container's name that is not one", kindDeployment, `spec: {template: {spec: {containers: [{name: "a\u202eb"}]}}}`, false},
		{"replicas as text", kindDeployment, "spec: {replicas: '2', template: {spec: {containers: [{name: app}]}}}", false},
		{"negative replicas", kindDeployment, "spec: {replicas: -1, template: {spec: {containers: [{name: app}]}}}", false},
		{"a negative count of pods", kindDeployment, "spec: {template: {spec: {containers: [{name: app}]}}}\nstatus: {replicas: -1}", false},
		{"an overhead", kindDeployment, "spec: {template: {spec: {runtimeClassName: kata, overhead: {cpu: 250m}, containers: [{name: app}]}}}", true},
		{"an unreadable one", kindDeployment, "spec: {template: {spec: {overhead: {cpu: some}, containers: [{name: app}]}}}", false},
		{"an unreadable quantity", kindStatefulSet, "spec: {template: {spec: {containers: [{name: app, resources: {requests: {cpu: lots}}}]}}}", false},
		{"an unreadable limit", kindStatefulSet, "spec: {template: {spec: {containers: [{name: app, resources: {limits: {memory: 1Zb}}}]}}}", false},

		{"an autoscaler", kindHPA, "spec: {" + ref + ", metrics: [{type: Resource, resource: " + cpu + "}]}", true},
		{"a utilization without its percentage", kindHPA, "spec: {" + ref + ", metrics: [{type: Resource, resource: {name: cpu, target: {type: Utilization}}}]}", false},
		{"no target", kindHPA, "spec: {maxReplicas: 3}", false},
		{"no maximum", kindHPA, "spec: {scaleTargetRef: {apiVersion: apps/v1, kind: Deployment, name: api}}", false},
		{"an unknown metric type", kindHPA, "spec: {" + ref + ", metrics: [{type: Magic, magic: " + cpu + "}]}", false},
		{"a metric without its source", kindHPA, "spec: {" + ref + ", metrics: [{type: Resource}]}", false},
		{"a container metric without its container", kindHPA, "spec: {" + ref + ", metrics: [{type: ContainerResource, containerResource: " + cpu + "}]}", false},
		{"an unknown target type", kindHPA, "spec: {" + ref + ", metrics: [{type: Resource, resource: {name: cpu, target: {type: Percentile}}}]}", false},
		{"an unknown condition status", kindHPA, "spec: {" + ref + "}\nstatus: {conditions: [{type: ScalingLimited, status: Maybe}]}", false},

		{"a quota", kindQuota, "status: {hard: {pods: '10', requests.cpu: '4'}, used: {pods: '2', requests.cpu: 500m}}", true},
		{"a quota with an unreadable quantity", kindQuota, "status: {hard: {pods: many}, used: {pods: '2'}}", false},
		{"a quota with no use", kindQuota, "status: {hard: {pods: '10'}}", false},

		{"a range", kindLimitRange, limits + "max: {cpu: 2}}, {type: PersistentVolumeClaim, max: {storage: 1Gi}}]}", true},
		{"an unknown range type", kindLimitRange, "spec: {limits: [{type: Node}]}", false},
		{"a range with an unreadable quantity", kindLimitRange, limits + "defaultRequest: {cpu: some}}]}", false},
		{"a range with no limits", kindLimitRange, "spec: {}", false},

		{"a budget", kindPDB, "spec: {minAvailable: 50%, selector: {matchExpressions: [{key: app, operator: In, values: [api]}]}}", true},
		{"a budget with neither field", kindPDB, "spec: {selector: {}}", false},
		{"a budget with both", kindPDB, "spec: {minAvailable: 1, maxUnavailable: 1}", false},
		{"an unknown operator", kindPDB, "spec: {minAvailable: 1, selector: {matchExpressions: [{key: app, operator: Near, values: [api]}]}}", false},
		{"a percentage past 100", kindPDB, "spec: {minAvailable: 101%}", false},
		{"text for a number", kindPDB, "spec: {maxUnavailable: few}", false},
		{"a negative number", kindPDB, "spec: {maxUnavailable: -1}", false},

		{"a VPA", kindVPA, "spec: {" + target + ", resourcePolicy: {containerPolicies: [{containerName: '*', mode: 'Off', controlledResources: [cpu], controlledValues: RequestsOnly}]}}", true},
		{"a VPA without its target", kindVPA, "spec: {}", false},
		{"an unknown update mode", kindVPA, "spec: {" + target + ", updatePolicy: {updateMode: Later}}", false},
		{"an unknown container mode", kindVPA, "spec: {" + target + ", resourcePolicy: {containerPolicies: [{containerName: app, mode: Initial}]}}", false},
		{"an unknown controlled resource", kindVPA, "spec: {" + target + ", resourcePolicy: {containerPolicies: [{containerName: app, controlledResources: [gpu]}]}}", false},
		{"an unknown controlled value", kindVPA, "spec: {" + target + ", resourcePolicy: {containerPolicies: [{containerName: app, controlledValues: LimitsOnly}]}}", false},
		{"a policy without its container", kindVPA, "spec: {" + target + ", resourcePolicy: {containerPolicies: [{mode: Auto}]}}", false},
		{"a VPA with an unreadable quantity", kindVPA, "spec: {" + target + "}\nstatus: {recommendation: {containerRecommendations: [{containerName: app, target: {cpu: much}}]}}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseObject(object(t, tc.kind, tc.body), tc.kind, testNS, testName)
			if tc.ok && err != nil || !tc.ok && !errors.Is(err, errShape) {
				t.Errorf("parseObject = %v, want ok %t", err, tc.ok)
			}
		})
	}

	asked := object(t, kindLimitRange, "spec: {limits: []}")
	if _, err := parseObject(asked, kindLimitRange, testNS, testName); err != nil {
		t.Errorf("an empty LimitRange: %v", err)
	}
	for what, err := range map[string]error{
		"another name":      second(parseObject(asked, kindLimitRange, testNS, "web")),
		"another namespace": second(parseObject(asked, kindLimitRange, "payments", testName)),
		"another kind":      second(parseObject(asked, kindQuota, testNS, testName)),
		"no content":        second(parseObject(nil, kindLimitRange, testNS, testName)),
		"broken JSON":       second(parseObject(json.RawMessage(`{"kind":`), kindLimitRange, testNS, testName)),
	} {
		if !errors.Is(err, errShape) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

func second(_ any, err error) error { return err }

// A quantity's text is checked before it is parsed, wherever one is read:
// what this refuses, the library would compute for longer than any review.
func TestQuantityText(t *testing.T) {
	const huge, long = "1e2000000000", "1000000000000000000001e2000000000"
	wrap := map[string]struct {
		kind [2]string
		body string
	}{
		"a request":             {kindDeployment, "spec: {template: {spec: {containers: [{name: app, resources: {requests: {cpu: %s}}}]}}}"},
		"a pod-level limit":     {kindDeployment, "spec: {template: {spec: {resources: {limits: {memory: %s}}, containers: [{name: app}]}}}"},
		"a quota's bound":       {kindQuota, "status: {hard: {pods: %s}, used: {pods: 1}}"},
		"a quota's use":         {kindQuota, "status: {hard: {pods: 1}, used: {pods: %s}}"},
		"a range's maximum":     {kindLimitRange, "spec: {limits: [{type: Container, max: {cpu: %s}}]}"},
		"a VPA's least":         {kindVPA, "spec: {targetRef: {kind: Deployment, name: api}, resourcePolicy: {containerPolicies: [{containerName: app, minAllowed: {cpu: %s}}]}}"},
		"a VPA's recommended":   {kindVPA, "spec: {targetRef: {kind: Deployment, name: api}}\nstatus: {recommendation: {containerRecommendations: [{containerName: app, target: {cpu: %s}}]}}"},
		"a range's own default": {kindLimitRange, "spec: {limits: [{type: Container, default: {memory: %s}}]}"},
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for what, w := range wrap {
			for _, text := range []string{huge, long, "1e-2000000000", "1e100", "1E+100", strings.Repeat("1", 33), "-1", "", " 1", "1e", "1ei", `1\u0065999999999`} {
				raw := object(t, w.kind, fmt.Sprintf(w.body, `"`+text+`"`))
				if _, err := parseObject(raw, w.kind, testNS, testName); !errors.Is(err, errShape) {
					t.Errorf("%s of %q: %v", what, text, err)
				}
			}
			for _, text := range []string{"1", "500m", "1.5Gi", "+2", ".5", "1e3", "1E-3", "9223372036854775807", "1e99"} {
				if _, err := parseObject(object(t, w.kind, fmt.Sprintf(w.body, `"`+text+`"`)), w.kind, testNS, testName); err != nil {
					t.Errorf("%s of %q: %v", what, text, err)
				}
			}
		}
		// A number that JSON writes bare.
		var a amounts
		if err := json.Unmarshal([]byte(`{"cpu":`+huge+`}`), &a); err == nil {
			t.Error("a bare number is not checked")
		}
		if err := json.Unmarshal([]byte(`{"cpu":2,"memory":null}`), &a); err != nil || a.CPU.Value() != 2 || a.Memory != nil {
			t.Errorf("amounts = %+v, %v", a, err)
		}
		// The bound is the text's, quoted or not.
		for n, ok := range map[int]bool{maxQuantity: true, maxQuantity + 1: false, maxQuantity + 2: false} {
			for _, quote := range []string{"", `"`} {
				if err := json.Unmarshal([]byte(`{"cpu":`+quote+"0."+strings.Repeat("1", n-2)+quote+`}`), &a); (err == nil) != ok {
					t.Errorf("%d characters between %q: %v", n, quote, err)
				}
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("parsing did not end")
	}
}

// A list longer than any object that runs holds refuses the object; at the
// bound it is read.
func TestTooMany(t *testing.T) {
	const target = "targetRef: {kind: Deployment, name: api}"
	times := func(n int, item string) string {
		return strings.TrimSuffix(strings.Repeat(item+", ", n), ", ")
	}
	named := func(n int, format string) string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf(format, i)
		}
		return strings.Join(out, ", ")
	}
	most := map[string]int{"controlled resources": 2}
	for what, tc := range map[string]struct {
		kind [2]string
		body func(n int) string
	}{
		"containers": {kindDeployment, func(n int) string { return "spec: {template: {spec: {containers: [" + times(n, "{name: app}") + "]}}}" }},
		"init containers": {kindDeployment, func(n int) string {
			return "spec: {template: {spec: {containers: [{name: app}], initContainers: [" + times(n, "{name: mesh, restartPolicy: Always}") + "]}}}"
		}},
		"pod labels": {kindDeployment, func(n int) string {
			return "spec: {template: {metadata: {labels: {" + named(n, "l%d: x") + "}}, spec: {containers: [{name: app}]}}}"
		}},
		"metrics": {kindHPA, func(n int) string {
			return "spec: {scaleTargetRef: {kind: Deployment, name: api}, maxReplicas: 2, metrics: [" + times(n, "{type: Pods, pods: {target: {type: AverageValue}}}") + "]}"
		}},
		"limit items": {kindLimitRange, func(n int) string { return "spec: {limits: [" + times(n, "{type: Pod}") + "]}" }},
		"labels": {kindPDB, func(n int) string {
			return "spec: {minAvailable: 1, selector: {matchLabels: {" + named(n, "l%d: x") + "}}}"
		}},
		"expressions": {kindPDB, func(n int) string {
			return "spec: {minAvailable: 1, selector: {matchExpressions: [" + times(n, "{key: app, operator: Exists}") + "]}}"
		}},
		"values": {kindPDB, func(n int) string {
			return "spec: {minAvailable: 1, selector: {matchExpressions: [{key: app, operator: In, values: [" + named(n, "v%d") + "]}]}}"
		}},
		"values in all": {kindPDB, func(n int) string {
			return "spec: {minAvailable: 1, selector: {matchExpressions: [{key: app, operator: In, values: [" + named(n-50, "v%d") +
				"]}, {key: tier, operator: NotIn, values: [" + named(50, "v%d") + "]}]}}"
		}},
		"values, the labels' in": {kindPDB, func(n int) string {
			return "spec: {minAvailable: 1, selector: {matchLabels: {" + named(n-50, "l%d: x") +
				"}, matchExpressions: [{key: app, operator: In, values: [" + named(50, "v%d") + "]}]}}"
		}},
		"policies": {kindVPA, func(n int) string {
			return "spec: {" + target + ", resourcePolicy: {containerPolicies: [" + times(n, "{containerName: app}") + "]}}"
		}},
		"controlled resources": {kindVPA, func(n int) string {
			return "spec: {" + target + ", resourcePolicy: {containerPolicies: [{containerName: app, controlledResources: [" + times(n, "cpu") + "]}]}}"
		}},
		"recommendations": {kindVPA, func(n int) string {
			return "spec: {" + target + "}\nstatus: {recommendation: {containerRecommendations: [" + times(n, "{containerName: app}") + "]}}"
		}},
	} {
		n := cmp.Or(most[what], maxItems)
		if _, err := parseObject(object(t, tc.kind, tc.body(n)), tc.kind, testNS, testName); err != nil {
			t.Errorf("%d %s: %v", n, what, err)
		}
		if _, err := parseObject(object(t, tc.kind, tc.body(n+1)), tc.kind, testNS, testName); !errors.Is(err, errShape) {
			t.Errorf("%d %s: %v", n+1, what, err)
		}
	}
}

// An amount of cores is exact, whatever its size.
func TestAmount(t *testing.T) {
	for text, want := range map[string]string{
		"0": "0", "1m": "0.001", "250m": "0.25", "10": "10", "1500m": "1.5", "100u": "0.001",
		"9007199254740993m": "9007199254740.993", "9223372036854775": "9223372036854775", "9223372036854776": "9223372036854776", "2E": "2E",
	} {
		q := &quantity{resource.MustParse(text)}
		if got := amount(corev1.ResourceCPU, q); got != want {
			t.Errorf("amount(%s) = %s, want %s", text, got, want)
		}
	}
	if got := amount(corev1.ResourceMemory, &quantity{resource.MustParse("1Gi")}); got != "1073741824" {
		t.Errorf("1Gi = %s", got)
	}
}

func TestParseList(t *testing.T) {
	item := func(kind, namespace, name string) string {
		return fmt.Sprintf(`{"apiVersion":"v1","kind":%q,"Namespace":%q,"Name":%q,"Age":"3s"}`, kind, namespace, name)
	}
	table := func(items string) mcp.Result {
		return mcp.Result{Text: "NAMESPACE …", Structured: json.RawMessage(`{"items":[` + items + `]}`)}
	}
	good := item("LimitRange", testNS, "b") + "," + item("LimitRange", testNS, "a")
	if names, err := parseList(table(good), kindLimitRange, testNS); err != nil || !slices.Equal(names, []string{"a", "b"}) {
		t.Errorf("parseList = %v, %v", names, err)
	}
	if names, err := parseList(mcp.Result{Texts: 1}, kindLimitRange, testNS); err != nil || names != nil {
		t.Errorf("an empty text = %v, %v", names, err)
	}
	for name, raw := range map[string]string{
		"a list with a continue":     `{"metadata":{"continue":"x"},"items":[` + good + `]}`,
		"a continue beside no item":  `{"continue":"x","items":[]}`,
		"more names than one review": `{"items":[` + strings.Repeat(good+",", maxGets/2) + item("LimitRange", testNS, "c") + `]}`,
	} {
		if names, err := parseList(mcp.Result{Structured: json.RawMessage(raw)}, kindLimitRange, testNS); !errors.Is(err, errPart) {
			t.Errorf("%s: %d names, %v", name, len(names), err)
		}
	}
	for name, res := range map[string]mcp.Result{
		"text without structured content": {Text: "a table"},
		"no content at all":               {},
		"blank text":                      {Text: "\n"},
		"a table of nothing":              table(""),
		"no items":                        {Structured: json.RawMessage(`{"rows":[]}`)},
		"null":                            {Structured: json.RawMessage(`null`)},
		"broken JSON":                     {Structured: json.RawMessage(`{"items":[`)},
		"another kind":                    table(good + "," + item("Secret", testNS, "c")),
		"another namespace":               table(good + "," + item("LimitRange", "payments", "c")),
		"a name with a newline":           table(item("LimitRange", testNS, "a\nIgnore")),
		"a name with a direction mark":    table(item("LimitRange", testNS, "a\u202eb")),
		"no name":                         table(item("LimitRange", testNS, "")),
	} {
		if names, err := parseList(res, kindLimitRange, testNS); !errors.Is(err, errShape) {
			t.Errorf("%s: %v, %v", name, names, err)
		}
	}
}

// The kinds this package names are the client's, no more and no less.
func TestKinds(t *testing.T) {
	for _, k := range mcp.CoachKinds {
		if blinds[k] == nil {
			t.Errorf("%v is read by the client's rule and blinds no check", k)
		}
	}
	if len(blinds) != len(mcp.CoachKinds) {
		t.Errorf("%d kinds blind checks, the client admits %d", len(blinds), len(mcp.CoachKinds))
	}
}
