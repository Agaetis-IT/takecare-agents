// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package collect

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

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
		cpu    = "{name: cpu, target: {type: Utilization}}"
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
		{"an unreadable quantity", kindStatefulSet, "spec: {template: {spec: {containers: [{name: app, resources: {requests: {cpu: lots}}}]}}}", false},
		{"an unreadable limit", kindStatefulSet, "spec: {template: {spec: {containers: [{name: app, resources: {limits: {memory: 1Zb}}}]}}}", false},

		{"an autoscaler", kindHPA, "spec: {" + ref + ", metrics: [{type: Resource, resource: " + cpu + "}]}", true},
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
	if names, err := parseList(mcp.Result{Text: "\n"}, kindLimitRange, testNS); err != nil || names != nil {
		t.Errorf("an empty answer = %v, %v", names, err)
	}
	for name, res := range map[string]mcp.Result{
		"text without structured content": {Text: "a table"},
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
