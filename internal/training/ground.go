// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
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
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// fieldOwner is the server-side apply field manager of the training
// commands.
const fieldOwner = "takecare-training"

// pollEvery is how often the waits read the cluster; tests shorten it.
var pollEvery = 5 * time.Second

// kubeGround is the training cluster's API, opened from its own
// kubeconfig. Its transport refuses any other API server and anything
// outside the demo's namespace.
type kubeGround struct {
	c client.Client
}

// NewGround opens the cluster of kubeconfig, the training state's file:
// its API server must be on this machine (k3d publishes it on the
// loopback), or nothing is opened.
func NewGround(kubeconfig string) (Ground, error) {
	b, err := os.ReadFile(kubeconfig) //nolint:gosec // G304: the training state's own kubeconfig
	if err != nil {
		return nil, fmt.Errorf("read the training kubeconfig: %w", err)
	}
	cfg, err := clientcmd.RESTConfigFromKubeConfig(b)
	if err != nil {
		return nil, fmt.Errorf("read the training kubeconfig: %w", err)
	}
	server, err := url.Parse(cfg.Host)
	if err != nil || !local(server.Hostname()) {
		return nil, fmt.Errorf("the training kubeconfig points at %q, not at a cluster on this machine: nothing done", cfg.Host)
	}
	cfg.Timeout = 30 * time.Second
	cfg.Wrap(groundOnly(server.Host))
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
	return &kubeGround{c: c}, nil
}

// local is a host name of this machine, as k3d writes it.
func local(host string) bool {
	if host == "localhost" || host == "host.docker.internal" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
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
// namespace only.
func (g *kubeGround) Apply(ctx context.Context, manifest []byte) error {
	var u unstructured.Unstructured
	if err := yaml.Unmarshal(manifest, &u.Object); err != nil {
		return err
	}
	if u.GetNamespace() != Namespace {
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
	demo := &v1alpha1.TakeCareDemo{Namespace: Namespace, Name: "demo"}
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

// groundPath is what the training client may reach: discovery, the
// demo's namespace, and the objects in it.
var groundPath = regexp.MustCompile(`^/(api|apis)(/[a-z0-9.-]+(/v[a-z0-9]+)?)?$|` +
	`^/api/v1/namespaces/` + Namespace + `(/(secrets|configmaps)(/[a-z0-9.-]+)?)?$|` +
	`^/apis/takecare\.agaetis\.fr/v1alpha1/namespaces/` + Namespace + `/takecare[a-z]+(/[a-z0-9.-]+)?$`)

// groundOnly refuses, before it leaves the process, a request to another
// host than the training cluster's API server, outside groundPath, or
// with a method other than a read or an apply.
func groundOnly(host string) func(http.RoundTripper) http.RoundTripper {
	return func(next http.RoundTripper) http.RoundTripper {
		return roundTripper(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host != host || !groundPath.MatchString(req.URL.Path) ||
				!slices.Contains([]string{http.MethodGet, http.MethodPatch}, req.Method) {
				return nil, fmt.Errorf("takecare training writes only into its own cluster's %s namespace: %s %s%s refused",
					Namespace, req.Method, req.URL.Host, req.URL.Path)
			}
			return next.RoundTrip(req)
		})
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
