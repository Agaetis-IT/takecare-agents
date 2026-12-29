// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// fieldOwner is the server-side apply field manager of the training
// commands.
const fieldOwner = "takecare-training"

// pollEvery is how often the waits read the cluster; tests shorten it.
var pollEvery = 5 * time.Second

// kubeGround is the training cluster's API, opened from what the guard
// proved. Its transport refuses any other API server and anything
// outside the demo's namespace.
type kubeGround struct {
	c client.Client
}

// NewGround opens the training cluster the guard proved.
func NewGround(cluster *Cluster) (Ground, error) {
	cfg, host, err := cluster.config()
	if err != nil {
		return nil, err
	}
	cfg.Wrap(groundOnly(host))
	c, err := newClient(cfg)
	if err != nil {
		return nil, err
	}
	return &kubeGround{c: c}, nil
}

func newClient(cfg *rest.Config) (client.Client, error) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		return nil, err
	}
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		return nil, err
	}
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return nil, fmt.Errorf("open the training cluster: %w", err)
	}
	return c, nil
}

func (g *kubeGround) apply(ctx context.Context, obj runtime.ApplyConfiguration) error {
	return g.c.Apply(ctx, obj, client.FieldOwner(fieldOwner), client.ForceOwnership)
}

// Secrets applies the namespace and the model key's Secret, and the fake
// forge's material unless the one in place is complete and current.
func (g *kubeGround) Secrets(ctx context.Context, modelKey []byte, now time.Time) error {
	if err := g.apply(ctx, corev1ac.Namespace(Namespace)); err != nil {
		return fmt.Errorf("apply the namespace %s: %w", Namespace, err)
	}
	if err := g.apply(ctx, corev1ac.Secret(ModelSecret, Namespace).WithData(map[string][]byte{"apiKey": modelKey})); err != nil {
		return fmt.Errorf("apply the Secret %s: %w", ModelSecret, err)
	}
	if ok, err := g.forgeCurrent(ctx, now); err != nil || ok {
		return err
	}
	f, err := newForge(now)
	if err != nil {
		return fmt.Errorf("make the fake forge's material: %w", err)
	}
	objs := []runtime.ApplyConfiguration{
		corev1ac.Secret(ForgeTLS, Namespace).WithType(corev1.SecretTypeTLS).
			WithData(map[string][]byte{corev1.TLSCertKey: f.cert, corev1.TLSPrivateKeyKey: f.key}),
		corev1ac.Secret(ForgeTokens, Namespace).WithData(f.tokens),
		corev1ac.ConfigMap(DemoCA, Namespace).WithData(map[string]string{"ca.crt": string(f.caCert)}),
	}
	for _, o := range objs {
		if err := g.apply(ctx, o); err != nil {
			return fmt.Errorf("apply the fake forge's material: %w", err)
		}
	}
	return nil
}

// forgeCurrent reports whether the three objects are there, every token
// set and the certificate valid for more than a day.
func (g *kubeGround) forgeCurrent(ctx context.Context, now time.Time) (bool, error) {
	var tls, tokens corev1.Secret
	var ca corev1.ConfigMap
	for _, o := range []struct {
		name string
		obj  client.Object
	}{{ForgeTLS, &tls}, {ForgeTokens, &tokens}, {DemoCA, &ca}} {
		if err := g.c.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: o.name}, o.obj); err != nil {
			if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
				return false, nil
			}
			return false, fmt.Errorf("read %s: %w", o.name, err)
		}
	}
	for _, k := range ForgeTokenKeys {
		if len(tokens.Data[k]) == 0 {
			return false, nil
		}
	}
	return ca.Data["ca.crt"] != "" && current(tls.Data[corev1.TLSCertKey], now), nil
}

// Apply server-side applies one of the demo's manifests, in the demo's
// namespace only but for the Pisteur, which has none.
func (g *kubeGround) Apply(ctx context.Context, manifest []byte) error {
	var u unstructured.Unstructured
	if err := yaml.Unmarshal(manifest, &u.Object); err != nil {
		return err
	}
	// The Pisteur has no namespace: main is the one there is.
	pisteur := u.GetKind() == v1alpha1.KindTakeCarePisteur && u.GetNamespace() == "" && u.GetName() == demoPisteur
	if u.GetNamespace() != Namespace && !pisteur {
		return fmt.Errorf("%s %s is not in %s", u.GetKind(), u.GetName(), Namespace)
	}
	return g.apply(ctx, client.ApplyConfigurationFromUnstructured(&u))
}

// waited are the objects up waits for, as hack/demo.sh does, every
// TakeCareConnector of the namespace besides.
var waited = []struct {
	obj  func() client.Object
	name string
}{
	{func() client.Object { return &v1alpha1.TakeCarePlatform{} }, "main"},
	{func() client.Object { return &v1alpha1.TakeCareDemo{} }, "demo"},
	{func() client.Object { return &v1alpha1.TakeCareDoc{} }, "doc"},
	{func() client.Object { return &v1alpha1.TakeCareKine{} }, "kine"},
	{func() client.Object { return &v1alpha1.TakeCareMecano{} }, "mecano"},
	{func() client.Object { return &v1alpha1.TakeCarePisteur{} }, demoPisteur},
}

// WaitReady waits until every waited object and connector is Ready.
func (g *kubeGround) WaitReady(ctx context.Context, timeout time.Duration) error {
	return poll(ctx, timeout, func() (bool, string, error) {
		var pending []string
		for _, w := range waited {
			obj := w.obj()
			if err := g.c.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: w.name}, obj); err != nil {
				pending = append(pending, fmt.Sprintf("%T %s: %v", obj, w.name, err))
				continue
			}
			if msg, ok := readyOf(obj); !ok {
				pending = append(pending, fmt.Sprintf("%s %s: %s", kindOf(obj), w.name, msg))
			}
		}
		var conns v1alpha1.TakeCareConnectorList
		if err := g.c.List(ctx, &conns, client.InNamespace(Namespace)); err != nil {
			return false, "", err
		}
		if len(conns.Items) == 0 {
			pending = append(pending, "no TakeCareConnector yet")
		}
		for i := range conns.Items {
			if msg, ok := readyOf(&conns.Items[i]); !ok {
				pending = append(pending, fmt.Sprintf("TakeCareConnector %s: %s", conns.Items[i].Name, msg))
			}
		}
		return len(pending) == 0, strings.Join(pending, "\n  "), nil
	})
}

// Reset sets the demo's reset annotation and waits until the demo has
// handled that very value and is Ready again.
func (g *kubeGround) Reset(ctx context.Context, now time.Time, timeout time.Duration) error {
	value := strconv.FormatInt(now.Unix(), 10)
	body, err := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]string{v1alpha1.AnnotationReset: value}}})
	if err != nil {
		return err
	}
	demo := &v1alpha1.TakeCareDemo{Namespace: demoKey.Namespace, Name: demoKey.Name}
	if err := g.c.Patch(ctx, demo, client.RawPatch(types.MergePatchType, body), client.FieldOwner(fieldOwner)); err != nil {
		return fmt.Errorf("ask the demo for its reset: %w", err)
	}
	return poll(ctx, timeout, func() (bool, string, error) {
		if err := g.c.Get(ctx, client.ObjectKeyFromObject(demo), demo); err != nil {
			return false, "", err
		}
		return demo.Status.LastHandled.Reset == value && demo.Status.Phase == v1alpha1.DemoReady,
			"the demo is " + string(demo.Status.Phase), nil
	})
}

// demoKey is the demo's TakeCareDemo, which the demo profile names demo.
var demoKey = client.ObjectKey{Namespace: Namespace, Name: "demo"}

// Demo reads the TakeCareDemo.
func (g *kubeGround) Demo(ctx context.Context) (*v1alpha1.TakeCareDemo, error) {
	return readDemo(ctx, g.c)
}

func readDemo(ctx context.Context, c client.Reader) (*v1alpha1.TakeCareDemo, error) {
	var d v1alpha1.TakeCareDemo
	if err := c.Get(ctx, demoKey, &d); err != nil {
		return nil, fmt.Errorf("read the TakeCareDemo %s: %w", demoKey.Name, err)
	}
	return &d, nil
}

// SwitchScenario sets the demo's spec.scenario with a merge patch of that
// field alone.
func (g *kubeGround) SwitchScenario(ctx context.Context, scenario string) error {
	if err := g.mergePatchDemo(ctx, map[string]any{"spec": map[string]any{"scenario": scenario}}); err != nil {
		return fmt.Errorf("switch the demo to %s: %w", scenario, err)
	}
	return nil
}

// StartIncident sets the incident annotation to a value of its own, and
// waits until the demo has handled that very value and its fault is in
// place (its expected alert window set).
func (g *kubeGround) StartIncident(ctx context.Context, now time.Time, timeout time.Duration) (*v1alpha1.TakeCareDemo, error) {
	value := strconv.FormatInt(now.UnixMilli(), 10)
	if err := g.mergePatchDemo(ctx, map[string]any{"metadata": map[string]any{"annotations": map[string]string{v1alpha1.AnnotationIncident: value}}}); err != nil {
		return nil, fmt.Errorf("start the demo's incident: %w", err)
	}
	var d *v1alpha1.TakeCareDemo
	err := poll(ctx, timeout, func() (bool, string, error) {
		var err error
		if d, err = g.Demo(ctx); err != nil {
			return false, "", err
		}
		return d.Status.LastHandled.Incident == value && d.Status.IncidentStartedAt != nil && d.Status.ExpectedAlertWindow != nil,
			"the demo is " + cmp.Or(string(d.Status.Phase), "not ready") + ": its fault is not in place yet", nil
	})
	if err != nil {
		return nil, fmt.Errorf("the incident's fault: %w", err)
	}
	return d, nil
}

func (g *kubeGround) mergePatchDemo(ctx context.Context, patch map[string]any) error {
	body, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	demo := &v1alpha1.TakeCareDemo{Namespace: demoKey.Namespace, Name: demoKey.Name}
	return g.c.Patch(ctx, demo, client.RawPatch(types.MergePatchType, body), client.FieldOwner(fieldOwner))
}

// poll calls check every pollEvery until it is done, ctx ends or timeout
// passes; the error then carries check's last word.
func poll(ctx context.Context, timeout time.Duration, check func() (bool, string, error)) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	last := ""
	for {
		done, msg, err := check()
		if err == nil && done {
			return nil
		}
		if err != nil {
			last = err.Error()
		} else {
			last = msg
		}
		select {
		case <-ctx.Done():
			// Ctrl-C cancels the command's context: an interruption,
			// not a timeout.
			if errors.Is(ctx.Err(), context.Canceled) {
				return fmt.Errorf("interrupted while waiting: %w:\n  %s", ctx.Err(), last)
			}
			return fmt.Errorf("not Ready after %s:\n  %s", timeout, last)
		case <-time.After(pollEvery):
		}
	}
}

// readyOf reads an object's Ready condition from its status.
func readyOf(obj client.Object) (string, bool) {
	u, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return err.Error(), false
	}
	conds, _, _ := unstructured.NestedSlice(u, "status", "conditions")
	for _, c := range conds {
		m, _ := c.(map[string]any)
		if m["type"] == v1alpha1.ConditionReady {
			return fmt.Sprintf("%v: %v", m["reason"], m["message"]), m["status"] == string(metav1.ConditionTrue)
		}
	}
	return "no Ready condition yet", false
}

func kindOf(obj client.Object) string {
	return strings.TrimPrefix(fmt.Sprintf("%T", obj), "*v1alpha1.")
}

// inGround starts the path of the demo namespace's TakeCare objects.
const inGround = `^/apis/takecare\.agaetis\.fr/v1alpha1/namespaces/` + Namespace

// discoveryPath is what a client reads to know the API's kinds.
const discoveryPath = `^/(api|apis)(/[a-z0-9.-]+(/v[a-z0-9]+)?)?$`

// groundRead is what the training client may read: discovery, the fake
// forge's material, the platform and the Pisteur, which have no namespace,
// and the demo namespace's TakeCare objects.
var groundRead = regexp.MustCompile(discoveryPath + `|` +
	`^/api/v1/namespaces/` + Namespace + `/(secrets/(` + ForgeTLS + `|` + ForgeTokens + `)|configmaps/` + DemoCA + `)$|` +
	`^/apis/takecare\.agaetis\.fr/v1alpha1/takecareplatforms/main$|` + pisteurPath + `|` +
	inGround + `/takecare[a-z]+(/[a-z0-9.-]+)?$`)

// groundApply is what a server-side apply may reach: the demo's
// namespace, the Secrets and the ConfigMap up writes, and the objects of
// the demo's manifests (demo/manifests), each by its name.
var groundApply = regexp.MustCompile(`^/api/v1/namespaces/` + Namespace +
	`(/secrets/(` + ModelSecret + `|` + ForgeTLS + `|` + ForgeTokens + `)|/configmaps/` + DemoCA + `)?$|` +
	inGround + `/(takecaredemos/demo|takecaredocs/doc|takecareintendants/intendant|takecarekines/kine)$|` +
	pisteurPath)

// patchType is a request's content type, without its parameters.
func patchType(req *http.Request) string {
	ct, _, _ := strings.Cut(req.Header.Get("Content-Type"), ";")
	return strings.TrimSpace(ct)
}

// applyPatch is a server-side apply's content type, in YAML or CBOR.
func applyPatch(req *http.Request) bool {
	ct := patchType(req)
	return ct == string(types.ApplyYAMLPatchType) || ct == string(types.ApplyCBORPatchType)
}

// groundAllows: a read in groundRead, a server-side apply in groundApply,
// and a merge patch of the demo's TakeCareDemo alone, whose scenario, reset
// and incident annotations the commands set so.
func groundAllows(req *http.Request) bool {
	switch {
	case req.Method == http.MethodGet:
		return groundRead.MatchString(req.URL.Path)
	case req.Method != http.MethodPatch:
		return false
	case applyPatch(req):
		return groundApply.MatchString(req.URL.Path)
	default:
		return patchType(req) == string(types.MergePatchType) && req.URL.Path == demoObject
	}
}

// groundOnly is the fence of the training client (groundAllows).
func groundOnly(host string) func(http.RoundTripper) http.RoundTripper {
	return fence(host, "takecare training writes only into its own cluster's "+Namespace+" namespace", groundAllows)
}

// fence refuses, before it leaves the process, a request to another host
// than the training cluster's API server, one whose URL has an opaque part
// (sent in place of the path allows reads), one that asks to act as someone
// else, or one allows does not let through; rule says what is, in the
// refusal.
func fence(host, rule string, allows func(*http.Request) bool) func(http.RoundTripper) http.RoundTripper {
	return func(next http.RoundTripper) http.RoundTripper {
		return roundTripper(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host != host || req.URL.Opaque != "" || impersonates(req) || !allows(req) {
				return nil, fmt.Errorf("%s: %s %s%s refused", rule, req.Method, req.URL.Host, req.URL.Path)
			}
			resp, err := next.RoundTrip(req)
			// The API server redirects none of these requests: one that does
			// would send the next elsewhere.
			if err == nil && resp.StatusCode/100 == 3 {
				_ = resp.Body.Close()
				return nil, fmt.Errorf("%s: %s %s%s answered with a redirect, refused", rule, req.Method, req.URL.Host, req.URL.Path)
			}
			return resp, err
		})
	}
}

// impersonates says whether req carries one of the Impersonate-* headers.
func impersonates(req *http.Request) bool {
	for name := range req.Header {
		if strings.HasPrefix(http.CanonicalHeaderKey(name), "Impersonate-") {
			return true
		}
	}
	return false
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
