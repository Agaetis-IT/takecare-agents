// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package trainingtest gives the training commands' tests what the guard
// of spec 13 §13.6.1 checks: fake docker, k3d, helm and cosign, and an API
// server on this machine presenting the training cluster's CA.
package trainingtest

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// DemoPath is the path of the TakeCareDemo the guard reads.
const DemoPath = "/apis/takecare.agaetis.fr/v1alpha1/namespaces/takecare-system/takecaredemos/demo"

// Demo is the answer to that read on a training cluster.
const Demo = `{"apiVersion":"takecare.agaetis.fr/v1alpha1","kind":"TakeCareDemo","metadata":{"name":"demo","namespace":"takecare-system"}}`

// API is an API server on 127.0.0.1, with a CA of its own.
type API struct {
	// Port it listens on.
	Port string
	// CA is its CA's certificate, in PEM, and Digest the digest a record
	// holds of it.
	CA     []byte
	Digest string

	cert, key []byte // a client certificate and its key, in PEM
	mu        sync.Mutex
	requests  []string
}

// NewAPI starts an API server answering with handler, or with Demo alone
// when it is nil. It counts every request.
func NewAPI(t testing.TB, handler http.Handler) *API {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "training-ca"}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour)}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, caKey.Public(), caKey)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "training"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}, NotBefore: ca.NotBefore, NotAfter: ca.NotAfter}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca, key.Public(), caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(caDER)
	a := &API{Digest: "sha256:" + hex.EncodeToString(sum[:]),
		CA:   pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		cert: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		key:  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})}
	if handler == nil {
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != DemoPath {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, Demo)
		})
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.requests = append(a.requests, r.Method+" "+r.URL.Path)
		a.mu.Unlock()
		handler.ServeHTTP(w, r)
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // the refused handshakes
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	if _, a.Port, err = net.SplitHostPort(srv.Listener.Addr().String()); err != nil {
		t.Fatal(err)
	}
	return a
}

// Requests are the requests the server got, one "METHOD path" each.
func (a *API) Requests() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.requests...)
}

// Kubeconfig is the kubeconfig k3d writes for the cluster.
func (a *API) Kubeconfig() string {
	b64 := base64.StdEncoding.EncodeToString
	return "apiVersion: v1\nkind: Config\nclusters:\n- name: k3d-x\n  cluster:\n    server: https://127.0.0.1:" + a.Port +
		"\n    certificate-authority-data: " + b64(a.CA) +
		"\ncontexts:\n- name: k3d-x\n  context:\n    cluster: k3d-x\n    user: admin@k3d-x\ncurrent-context: k3d-x\nusers:\n- name: admin@k3d-x\n  user:\n" +
		"    client-certificate-data: " + b64(a.cert) + "\n    client-key-data: " + b64(a.key) + "\n"
}

// Containers are the lines docker ps gives for the running cluster, its
// nodes labeled with token and its load balancer with lbToken.
func (a *API) Containers(token, lbToken string) string {
	return "k3d-x-server-0\trunning\tserver\t" + token + "\t" + Made +
		"k3d-x-agent-0\trunning\tagent\t" + token + "\t" + Made +
		"k3d-x-serverlb\trunning\tloadbalancer\t" + lbToken + "\t80/tcp, 127.0.0.1:" + a.Port + "->6443/tcp" + Made
}

// Made ends the line docker ps gives for a container k3d made: its label
// app, and the network of the cluster takecare-training.
const Made = "\tk3d\tk3d-takecare-training\n"

// Endpoint is the Docker endpoint the fake docker context names, as a
// record holds it: the links of its socket's path resolved.
func Endpoint() string {
	const socket = "/var/run/docker.sock"
	if real, err := filepath.EvalSymlinks(socket); err == nil {
		return "unix://" + real
	}
	return "unix://" + socket
}

// Tools are the fake binaries, and Dir the directory they answer from.
type Tools struct {
	t        testing.TB
	Bin, Dir string
}

// NewTools installs the fake docker, k3d, helm and cosign (fake.sh) in a
// directory of their own. They create the cluster of api.
func NewTools(t testing.TB, api *API) *Tools {
	t.Helper()
	_, self, _, _ := runtime.Caller(0)
	f := &Tools{t: t, Bin: t.TempDir()}
	f.Dir = filepath.Join(f.Bin, "fake")
	if err := os.Mkdir(f.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"docker", "k3d", "helm", "cosign"} {
		if err := os.Symlink(filepath.Join(filepath.Dir(self), "fake.sh"), filepath.Join(f.Bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	f.Write("port", api.Port)
	f.Write("kubeconfig", api.Kubeconfig())
	return f
}

// Write sets one of the files the fakes answer from.
func (f *Tools) Write(name, content string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.Dir, name), []byte(content), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// Calls are the fakes' calls since the last one, one per line.
func (f *Tools) Calls() []string {
	b, _ := os.ReadFile(filepath.Join(f.Dir, "calls"))
	_ = os.Remove(filepath.Join(f.Dir, "calls"))
	if len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// Token is the owner token Install records.
const Token = "tok"

// Install puts in dir, the state directory of the cluster name, what a
// finished up leaves there, and has the fakes run that cluster.
func (f *Tools) Install(dir, name string, api *API) {
	f.t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		f.t.Fatal(err)
	}
	for file, content := range map[string]string{
		"record.json": `{"name":"` + name + `","token":"` + Token + `","caDigest":"` + api.Digest + `","endpoint":"` + Endpoint() + `","demoInstalled":true}`,
		"kubeconfig":  api.Kubeconfig(),
		"guide.lock":  `{"pid":1,"started":"2026-11-30T12:00:00Z"}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
			f.t.Fatal(err)
		}
	}
	f.Write("nodes", api.Containers(Token, Token))
}

// Files are the files and directories under dir, by path, with each
// file's content: what a test compares before and after a run.
func Files(t testing.TB, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			files[rel+"/"] = ""
			return nil
		}
		if d.Type() == os.ModeSymlink {
			files[rel], err = os.Readlink(path)
			return err
		}
		b, err := os.ReadFile(path) //nolint:gosec // G304: the test's own files
		files[rel] = string(b)
		return err
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return files
}
