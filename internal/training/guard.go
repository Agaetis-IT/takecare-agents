// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"k8s.io/client-go/rest"
	clientcmdv1 "k8s.io/client-go/tools/clientcmd/api/v1"
	"sigs.k8s.io/yaml"

	"github.com/agaetis-it/takecare-agents/internal/kubeview"
)

// The shared guard (spec 13 §13.6.1): five checks, in this order, before
// any request and any docker, k3d or helm call of every training command.
// up and down, which run on a cluster missing or half made, run those of
// their state's row (states.go).
type check int

const (
	checkDocker check = iota
	checkRecord
	checkOwner
	checkServer
	checkDemo
)

func (c check) String() string {
	return [...]string{"a local Docker endpoint", "the record", "the owner token",
		"this cluster's API server, on this machine", "the demo"}[c]
}

// GuardError is a check of the guard that failed: the command stopped
// there.
type GuardError struct {
	check check
	err   error
}

func (e *GuardError) Error() string {
	return fmt.Sprintf("check %d of the training guard failed (%s): %v", int(e.check), e.check, e.err)
}

func (e *GuardError) Unwrap() error { return e.err }

func refuse(c check, format string, args ...any) error {
	return &GuardError{check: c, err: fmt.Errorf(format, args...)}
}

// Cluster is a training cluster the guard proved: the one the command
// created, on this machine. The clients and the helm runner open from it
// only, and only the guard makes one that opens anything. It holds the
// checked kubeconfig in memory: a file changed after the check changes
// nothing.
type Cluster struct {
	t          *Trainer
	kubeconfig []byte
	rest       *rest.Config
	// appNamespace and platformNamespace are the demo's, as its
	// TakeCareDemo names them (check 4).
	appNamespace, platformNamespace string
}

// errNotProven refuses to open anything without the guard's result.
var errNotProven = errors.New("the training cluster was not checked by the guard: nothing done")

// config is a client's configuration on the cluster, and its host:port,
// which the client's fence holds the requests to.
func (c *Cluster) config() (*rest.Config, string, error) {
	if c == nil || c.rest == nil {
		return nil, "", errNotProven
	}
	cfg := rest.CopyConfig(c.rest)
	return cfg, strings.TrimPrefix(cfg.Host, "https://"), nil
}

// helm runs helm on the cluster, with a private copy of its kubeconfig.
func (c *Cluster) helm(ctx context.Context, args ...string) (stdout, stderr []byte, err error) {
	return c.t.runHelm(ctx, c.kubeconfig, args...)
}

// Guard runs the five checks on the recorded cluster, then removes what a
// killed run left in the state directory. It is what every command but up
// and down starts with.
func (t *Trainer) Guard(ctx context.Context) (*Cluster, error) {
	h, err := t.localHost(ctx)
	if err != nil {
		return nil, err
	}
	if err := t.checkDir(true); err != nil {
		return nil, err
	}
	rec, err := t.currentRecord()
	if err != nil {
		return nil, err
	}
	cs, err := h.containers(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.elsewhere(rec, cs, t.Command); err != nil {
		return nil, err
	}
	if err := t.owns(rec, cs); err != nil {
		return nil, err
	}
	kubeconfig, err := t.readKubeconfig()
	if err != nil {
		return nil, err
	}
	c, err := t.server(ctx, rec, cs, kubeconfig, 0)
	if err != nil {
		return nil, err
	}
	if err := c.demo(ctx, rec.DemoInstalled); err != nil {
		return nil, err
	}
	t.sweep(ctx)
	t.proven = c
	return c, nil
}

// readKubeconfig reads the state directory's kubeconfig, its owner's only.
func (t *Trainer) readKubeconfig() ([]byte, error) {
	fi, err := os.Stat(t.Kubeconfig())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, refuse(checkServer, "the training cluster %s has no kubeconfig yet (an up stopped before its end): %s finishes it", t.Name, t.command("up"))
	case err == nil && openToOthers(fi):
		return nil, refuse(checkServer, "the training kubeconfig is open to others: chmod 600 %s", shellQuote(t.Kubeconfig()))
	}
	b, err := os.ReadFile(t.Kubeconfig())
	if err != nil {
		return nil, refuse(checkServer, "read the training kubeconfig: %w", err)
	}
	return b, nil
}

// command is a training command to run, with the cluster's name when it is
// not the default one.
func (t *Trainer) command(sub string) string {
	s := "takecare training " + sub
	if t.Name != DefaultName {
		s += " --name " + t.Name
	}
	return s
}

// currentRecord is check 1: a record of the cluster, holding its owner
// token and its CA's digest.
func (t *Trainer) currentRecord() (*Record, error) {
	rec, err := t.loadRecord()
	if errors.Is(err, errNoRecord) {
		return nil, refuse(checkRecord, "no training cluster %s was created by takecare (no record in %s): %s creates one", t.Name, t.dir(), t.command("up"))
	}
	if err != nil {
		return nil, refuse(checkRecord, "%w", err)
	}
	if rec.CADigest == "" || rec.Endpoint == "" {
		return nil, refuse(checkRecord, "the training cluster %s has no CA digest or no Docker endpoint in its record (made by an earlier version of takecare, or by an up stopped while it created the cluster): run %s, then %s",
			t.Name, t.command("down"), t.command("up"))
	}
	return rec, nil
}

// container is one container labeled with the cluster's name. app is its
// label app, k3d on every container k3d made.
type container struct{ name, state, role, owner, ports, app string }

// The roles k3d gives its containers (their label k3d.role).
const (
	roleServer = "server"
	roleAgent  = "agent"
	roleLB     = "loadbalancer"
	roleNone   = "noRole"
)

func (c container) node() bool { return c.role == roleServer || c.role == roleAgent }

// containers lists the containers k3d made for the cluster, the load
// balancer, the tools and the stopped ones included.
func (h *host) containers(ctx context.Context) ([]container, error) {
	out, err := h.docker(ctx, "ps", "--all", "--no-trunc", "--filter", "label=k3d.cluster="+h.t.Name,
		"--format", `{{.Names}}\t{{.State}}\t{{.Label "k3d.role"}}\t{{.Label "`+OwnerLabel+`"}}\t{{.Ports}}\t{{.Label "app"}}`)
	if err != nil {
		return nil, refuse(checkOwner, "list the containers of the k3d cluster %s: %w", h.t.Name, err)
	}
	var cs []container
	for line := range strings.Lines(string(out)) {
		line = strings.TrimRight(line, "\r\n")
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 6 {
			return nil, refuse(checkOwner, "docker ps gave a line of %d fields, want 6: %q", len(f), line)
		}
		cs = append(cs, container{name: f[0], state: f[1], role: f[2], owner: f[3], ports: f[4], app: f[5]})
	}
	return cs, nil
}

// names lists the containers keep holds of, for a message.
func names(cs []container, keep func(container) bool) []string {
	var out []string
	for _, c := range cs {
		if keep(c) {
			out = append(out, kubeview.Line(c.name))
		}
	}
	return out
}

func isNode(c container) bool { return c.node() }
func isLB(c container) bool   { return c.role == roleLB }

// owns is check 2: at least one server or agent node, each carrying the
// record's token, and exactly one load balancer, carrying it too. The load
// balancer of a record without a CA digest, which only down accepts, may
// carry none: an earlier version did not label it.
func (t *Trainer) owns(rec *Record, cs []container) error {
	if len(names(cs, isNode)) == 0 {
		return refuse(checkOwner, "the training cluster %s is recorded but has no server or agent node: %s creates it again", t.Name, t.command("up"))
	}
	if foreign := names(cs, func(c container) bool { return c.node() && c.owner != rec.Token }); len(foreign) > 0 {
		return refuse(checkOwner, "the k3d cluster %s is not the one takecare created: the %s label of %s does not match %s",
			t.Name, OwnerLabel, strings.Join(foreign, ", "), t.recordPath())
	}
	lbs := names(cs, isLB)
	if len(lbs) == 0 {
		return refuse(checkOwner, "the k3d cluster %s has no load balancer (an up stopped while it created the cluster leaves it so): remove its containers yourself (docker rm -f -v %s), then run %s",
			t.Name, strings.Join(names(cs, func(container) bool { return true }), " "), t.command("down"))
	}
	if len(lbs) > 1 {
		return refuse(checkOwner, "the k3d cluster %s has %d load balancers, want one: %s", t.Name, len(lbs), strings.Join(lbs, ", "))
	}
	if foreign := names(cs, func(c container) bool {
		return isLB(c) && c.owner != rec.Token && (rec.CADigest != "" || c.owner != "")
	}); len(foreign) > 0 {
		way := ""
		if cs[slices.IndexFunc(cs, isLB)].owner == "" {
			way = fmt.Sprintf(". It carries none: if this cluster is yours to delete, remove its containers yourself (docker rm -f -v %s), then run %s",
				strings.Join(names(cs, func(container) bool { return true }), " "), t.command("down"))
		}
		return refuse(checkOwner, "the k3d cluster %s is not the one takecare created: the %s label of its load balancer %s does not match %s%s",
			t.Name, OwnerLabel, foreign[0], t.recordPath(), way)
	}
	return nil
}

// ownsAll is check 2 before a deletion. k3d cluster delete removes, by
// name, every container labeled app=k3d and k3d.cluster=<name>, whoever
// made it (k3d v5.9.0, pkg/client/cluster.go): one that carries no token
// of the record's is refused, unless it is k3d's own tools container. A
// registry is refused too, even one k3d would keep: takecare makes none.
func (t *Trainer) ownsAll(rec *Record, cs []container) error {
	if err := t.owns(rec, cs); err != nil {
		return err
	}
	tools := "k3d-" + t.Name + "-tools"
	others := names(cs, func(c container) bool {
		// owns proved the nodes and the load balancer.
		if c.app != "k3d" || c.node() || isLB(c) || c.owner == rec.Token {
			return false
		}
		return c.role != roleNone || c.name != tools
	})
	if len(others) > 0 {
		return refuse(checkOwner, "the k3d cluster %s holds, and k3d may delete with it, containers takecare did not create: %s: nothing deleted. Keep what you need of them, remove them yourself (docker rm -f -v %s), then run %s",
			t.Name, strings.Join(others, ", "), strings.Join(others, " "), t.command("down"))
	}
	return nil
}

// stopped names the cluster's nodes and load balancer that do not run.
func stopped(cs []container) []string {
	return names(cs, func(c container) bool { return (c.node() || isLB(c)) && c.state != "running" })
}

// apiHost is the only address the API server may be published on.
const apiHost = "127.0.0.1"

// apiPort is the container port of the API server on the load balancer.
const apiPort = "6443/tcp"

// published reads, from docker ps's ports, the port of 127.0.0.1 the load
// balancer publishes the API server on.
func published(cs []container) (string, error) {
	lb := cs[slices.IndexFunc(cs, isLB)]
	var found []string
	for p := range strings.SplitSeq(lb.ports, ", ") {
		if binding, ok := strings.CutSuffix(p, "->"+apiPort); ok {
			found = append(found, binding)
		}
	}
	if len(found) != 1 {
		return "", fmt.Errorf("the load balancer %s publishes %s %d times, want once (%q)", kubeview.Line(lb.name), apiPort, len(found), lb.ports)
	}
	port, ok := strings.CutPrefix(found[0], apiHost+":")
	if n, err := strconv.ParseUint(port, 10, 16); !ok || err != nil || n == 0 {
		return "", fmt.Errorf("the load balancer %s publishes the API server on %q, not on %s only", kubeview.Line(lb.name), found[0], apiHost)
	}
	return port, nil
}

// server is check 3: the kubeconfig names the address and the port Docker
// publishes for this cluster's load balancer, and the server there
// presents the recorded CA. The handshake sends no request; it is tried
// again for wait, for an API server that is starting.
func (t *Trainer) server(ctx context.Context, rec *Record, cs []container, kubeconfig []byte, wait time.Duration) (*Cluster, error) {
	if down := stopped(cs); len(down) > 0 {
		return nil, refuse(checkServer, "the training cluster %s is stopped (%s): %s starts it", t.Name, strings.Join(down, ", "), t.command("up"))
	}
	port, err := published(cs)
	if err != nil {
		return nil, refuse(checkServer, "%w", err)
	}
	cluster, user, err := entries(kubeconfig)
	if err != nil {
		return nil, refuse(checkServer, "the training kubeconfig %w", err)
	}
	address := net.JoinHostPort(apiHost, port)
	if want := "https://" + address; cluster.Server != want {
		return nil, refuse(checkServer, "the training kubeconfig names the API server %q, not %q, where Docker publishes this cluster's", redact(cluster.Server), want)
	}
	ca, err := oneCertificate(cluster.CertificateAuthorityData)
	if err != nil {
		return nil, refuse(checkServer, "the training kubeconfig's certificate authority: %w", err)
	}
	if got := caDigest(ca); got != rec.CADigest {
		return nil, refuse(checkServer, "the training kubeconfig's certificate authority has the digest %s, the record %s: not the cluster takecare created", got, kubeview.Line(rec.CADigest))
	}
	if err := handshake(ctx, address, ca, wait); err != nil {
		return nil, refuse(checkServer, "the API server at %s does not present the training cluster's certificate: %w", address, err)
	}
	return &Cluster{t: t, kubeconfig: kubeconfig, rest: &rest.Config{
		Host:     "https://" + address,
		CAData:   cluster.CertificateAuthorityData,
		CertData: user.ClientCertificateData, KeyData: user.ClientKeyData,
		// Never through a proxy of the person's environment.
		Proxy:   func(*http.Request) (*url.URL, error) { return nil, nil },
		Timeout: requestTimeout,
	}}, nil
}

// requestTimeout bounds each request to the training cluster; client-go
// also puts it in the request's query.
const requestTimeout = 30 * time.Second

// entries reads the one cluster and the one user of a kubeconfig k3d
// wrote, and refuses anything else in it: a second entry, a current
// context that selects none, a setting that weakens or redirects the
// connection, a command run for credentials.
func entries(kubeconfig []byte) (*clientcmdv1.Cluster, *clientcmdv1.AuthInfo, error) {
	var kc clientcmdv1.Config
	if err := yaml.UnmarshalStrict(kubeconfig, &kc); err != nil {
		// The parser's error may quote the file, which holds a key.
		return nil, nil, errors.New("cannot be read as a kubeconfig")
	}
	if len(kc.Clusters) != 1 || len(kc.AuthInfos) != 1 || len(kc.Contexts) != 1 {
		return nil, nil, fmt.Errorf("holds %d clusters, %d users and %d contexts, want one of each", len(kc.Clusters), len(kc.AuthInfos), len(kc.Contexts))
	}
	cluster, user, kctx := kc.Clusters[0], kc.AuthInfos[0], kc.Contexts[0]
	if kc.CurrentContext == "" || kc.CurrentContext != kctx.Name {
		return nil, nil, fmt.Errorf("has the current context %q, not its context %q", kubeview.Line(kc.CurrentContext), kubeview.Line(kctx.Name))
	}
	if kctx.Context.Cluster != cluster.Name || kctx.Context.AuthInfo != user.Name {
		return nil, nil, errors.New("has a context that does not name its cluster and its user")
	}
	c, u := cluster.Cluster, user.AuthInfo
	for _, s := range []struct {
		name string
		set  bool
	}{
		{"insecure-skip-tls-verify", c.InsecureSkipTLSVerify},
		{"proxy-url", c.ProxyURL != ""},
		{"tls-server-name", c.TLSServerName != ""},
		{"a certificate-authority path", c.CertificateAuthority != ""},
		{"exec", u.Exec != nil},
		{"auth-provider", u.AuthProvider != nil},
	} {
		if s.set {
			return nil, nil, fmt.Errorf("sets %s, which takecare never writes", s.name)
		}
	}
	if !reflect.DeepEqual(c, clientcmdv1.Cluster{Server: c.Server, CertificateAuthorityData: c.CertificateAuthorityData}) ||
		!reflect.DeepEqual(u, clientcmdv1.AuthInfo{ClientCertificateData: u.ClientCertificateData, ClientKeyData: u.ClientKeyData}) ||
		len(u.ClientCertificateData) == 0 || len(u.ClientKeyData) == 0 {
		return nil, nil, errors.New("holds more or less than a server, its certificate authority, a client certificate and its key")
	}
	return &c, &u, nil
}

// pemCertificate is the type of a certificate's PEM block.
const pemCertificate = "CERTIFICATE"

// oneCertificate parses exactly one X.509 certificate, in PEM.
func oneCertificate(data []byte) (*x509.Certificate, error) {
	block, more := pem.Decode(data)
	if block == nil || block.Type != pemCertificate || len(bytes.TrimSpace(more)) > 0 {
		return nil, errors.New("not exactly one certificate")
	}
	return x509.ParseCertificate(block.Bytes)
}

// caDigest is a certificate's digest, as the record holds it: the SHA-256
// of its DER bytes.
func caDigest(ca *x509.Certificate) string {
	sum := sha256.Sum256(ca.Raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// handshake checks that the server at address presents a certificate
// signed by ca, the only root, then closes the connection: it presents no
// client certificate and sends no request.
func handshake(ctx context.Context, address string, ca *x509.Certificate, wait time.Duration) error {
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 5 * time.Second}, Config: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	deadline := time.Now().Add(wait)
	for {
		tryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		conn, err := d.DialContext(tryCtx, "tcp", address)
		cancel()
		if err == nil {
			return conn.Close()
		}
		if !time.Now().Before(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(time.Second, wait/10)):
		}
	}
}

// demoObject is the path of the demo's TakeCareDemo.
const demoObject = "/apis/takecare.agaetis.fr/v1alpha1/namespaces/" + Namespace + "/takecaredemos/demo"

// demo is check 4: the cluster's TakeCareDemo exists. This GET is the only
// request the guard sends, and its transport lets through no other. On a
// cluster whose first up never ended (not installed), up alone finishes it.
func (c *Cluster) demo(ctx context.Context, installed bool) error {
	cfg, address, err := c.config()
	if err != nil {
		return err
	}
	cfg.Wrap(fence(address, "the guard only reads its own cluster's TakeCareDemo", func(req *http.Request) bool {
		return req.Method == http.MethodGet && req.URL.Path == demoObject
	}))
	hc, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return refuse(checkDemo, "open the training cluster: %w", err)
	}
	defer hc.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.Host+demoObject, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return refuse(checkDemo, "read the TakeCareDemo %s: %w", demoKey.Name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		if !installed {
			return refuse(checkDemo, "the cluster has no TakeCareDemo %s in %s yet (an up stopped before its end): %s finishes it", demoKey.Name, Namespace, c.t.command("up"))
		}
		return refuse(checkDemo, "the cluster has no TakeCareDemo %s in %s: %s, then %s", demoKey.Name, Namespace, c.t.command("down"), c.t.command("up"))
	}
	var got struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
		Spec struct {
			AppNamespace      string `json:"appNamespace"`
			PlatformNamespace string `json:"platformNamespace"`
		} `json:"spec"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&got); resp.StatusCode != http.StatusOK || err != nil ||
		got.Kind != "TakeCareDemo" || got.Metadata.Name != demoKey.Name {
		return refuse(checkDemo, "read the TakeCareDemo %s: the API server answered %s", demoKey.Name, resp.Status)
	}
	// The API's defaults, when the answer names none.
	c.appNamespace = cmp.Or(got.Spec.AppNamespace, "demo-apps")
	c.platformNamespace = cmp.Or(got.Spec.PlatformNamespace, "ack-system")
	return nil
}
