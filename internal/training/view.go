// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/kubeact"
)

// reportAddon is the label of the report server's pods in the demo, which
// publishes to the server's log (values-demo.yaml, addons.reportLog).
const reportAddon = "report-log"

// maxLog bounds what follow reads of the report server's log.
const maxLog = 1 << 20

// kubeView reads the training cluster: its transport lets GET requests
// to the demo's namespace only through.
type kubeView struct {
	kubeReader
	pods corev1client.PodsGetter
}

// kubeReader holds the client a view reads with, and gives its reads only.
type kubeReader struct{ c client.Client }

func (r kubeReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object) error {
	return r.c.Get(ctx, key, obj)
}

func (r kubeReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	return r.c.List(ctx, list, opts...)
}

// NewView opens the training cluster the guard proved, to read only: its
// transport refuses every request but a read of the demo's namespace.
func NewView(cluster *Cluster) (View, error) {
	cfg, host, err := cluster.config()
	if err != nil {
		return nil, err
	}
	cfg.Wrap(viewOnly(host))
	c, err := newClient(cfg)
	if err != nil {
		return nil, err
	}
	pods, err := corev1client.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("open the training cluster: %w", err)
	}
	return &kubeView{kubeReader: kubeReader{c}, pods: pods}, nil
}

func (v *kubeView) Demo(ctx context.Context) (*v1alpha1.TakeCareDemo, error) {
	return readDemo(ctx, v.c)
}

func (v *kubeView) Investigations(ctx context.Context, appNamespace string) ([]v1alpha1.TakeCareInvestigation, error) {
	var l v1alpha1.TakeCareInvestigationList
	if err := v.c.List(ctx, &l, client.InNamespace(Namespace), client.MatchingLabels{v1alpha1.LabelAlertNamespace: appNamespace}); err != nil {
		return nil, fmt.Errorf("list the investigations: %w", err)
	}
	return l.Items, nil
}

// Byline reads the nickname of the Doc, the Kiné or the Mécano; another
// kind, or a role that cannot be read, is named Kind/name.
func (v *kubeView) Byline(ctx context.Context, ref v1alpha1.RoleRef) string {
	key := client.ObjectKey{Namespace: Namespace, Name: ref.Name}
	var nickname v1alpha1.DisplayName
	switch ref.Kind {
	case v1alpha1.KindTakeCareDoc:
		var o v1alpha1.TakeCareDoc
		if v.c.Get(ctx, key, &o) == nil {
			nickname = o.Spec.DisplayName
		}
	case v1alpha1.KindTakeCareKine:
		var o v1alpha1.TakeCareKine
		if v.c.Get(ctx, key, &o) == nil {
			nickname = o.Spec.DisplayName
		}
	case v1alpha1.KindTakeCareMecano:
		var o v1alpha1.TakeCareMecano
		if v.c.Get(ctx, key, &o) == nil {
			nickname = o.Spec.DisplayName
		}
	}
	return nickname.Byline(ref.Kind + "/" + ref.Name)
}

// Posts reads the report server's log since a time, and returns the
// messages it wrote there.
func (v *kubeView) Posts(ctx context.Context, since time.Time) ([]Post, error) {
	var pods corev1.PodList
	if err := v.c.List(ctx, &pods, client.InNamespace(Namespace), client.MatchingLabels{"takecare.agaetis.fr/addon": reportAddon}); err != nil {
		return nil, fmt.Errorf("list the report server's pods: %w", err)
	}
	var posts []Post
	for _, p := range pods.Items {
		if p.Status.Phase != corev1.PodRunning {
			continue
		}
		limit := int64(maxLog)
		raw, err := v.pods.Pods(Namespace).GetLogs(p.Name, &corev1.PodLogOptions{SinceTime: &metav1.Time{Time: since}, LimitBytes: &limit}).DoRaw(ctx)
		if err != nil {
			return posts, fmt.Errorf("read the log of %s: %w", p.Name, err)
		}
		posts = append(posts, logPosts(raw)...)
	}
	return posts, nil
}

// logPosts reads the messages the report server logged, one JSON line
// each (internal/reportslack, log mode).
func logPosts(raw []byte) []Post {
	var posts []Post
	s := bufio.NewScanner(bytes.NewReader(raw))
	s.Buffer(make([]byte, 0, 64<<10), maxLog)
	for s.Scan() {
		var line struct {
			Msg         string `json:"msg"`
			Destination string `json:"destination"`
			Text        string `json:"text"`
		}
		if json.Unmarshal(s.Bytes(), &line) == nil && line.Msg == "message" {
			posts = append(posts, Post{Destination: line.Destination, Text: line.Text})
		}
	}
	return posts
}

// viewPath is what the read-only client may reach: discovery, the
// TakeCare objects of the demo's namespace, its pods and their logs.
var viewPath = regexp.MustCompile(discoveryPath + `|` +
	`^/api/v1/namespaces/` + Namespace + `/pods(/[a-z0-9.-]+/log)?$|` +
	inGround + `/takecare[a-z]+(/[a-z0-9.-]+)?$`)

// viewOnly refuses, before it leaves the process, any request but a GET
// within viewPath on the training cluster's API server.
func viewOnly(host string) func(http.RoundTripper) http.RoundTripper {
	return fence(host, "takecare training only reads its own cluster's "+Namespace+" namespace here", func(req *http.Request) bool {
		return req.Method == http.MethodGet && viewPath.MatchString(req.URL.Path)
	})
}

// NewVerdictWriter opens the training cluster the guard proved, with the
// write client of internal/kubeact: the person's verdict, with the
// kubeconfig's identity, and nothing else. Its transport holds
// the requests to the training cluster's API server, and the verdicts to
// the demo's namespace.
func NewVerdictWriter(cluster *Cluster) (VerdictWriter, error) {
	cfg, host, err := cluster.config()
	if err != nil {
		return nil, err
	}
	cfg.Wrap(verdictOnly(host))
	return kubeact.New(cfg)
}

// The requests a verdict takes: the SelfSubjectReview that names its
// actor, and the verdict's creation in the demo's namespace.
const (
	ssrPath          = "/apis/authentication.k8s.io/v1/selfsubjectreviews"
	verdictsInGround = "/apis/takecare.agaetis.fr/v1alpha1/namespaces/" + Namespace + "/takecareverdicts"
)

// verdictOnly refuses, before it leaves the process, any request but a
// POST of a SelfSubjectReview or of a verdict in the demo's namespace, on
// the training cluster's API server.
func verdictOnly(host string) func(http.RoundTripper) http.RoundTripper {
	return fence(host, "takecare training writes only your verdict into its own cluster's "+Namespace+" namespace", func(req *http.Request) bool {
		return req.Method == http.MethodPost && (req.URL.Path == ssrPath || req.URL.Path == verdictsInGround)
	})
}
