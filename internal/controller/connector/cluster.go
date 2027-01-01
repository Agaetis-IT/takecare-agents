// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/httpclient"
)

// Reasons of a remote cluster connector (ADR 0016).
const (
	ReasonTLSMaterialMissing = "TLSMaterialMissing"
)

// Keys of the TLS Secrets of a remote cluster connector.
const (
	keyCA   = "ca.crt"
	keyCert = "tls.crt"
	keyKey  = "tls.key"
	keyName = "name"
	keyKind = "kind"
)

const clusterTimeout = 30 * time.Second

// clusterClient is the operator's client to a remote cluster's front: its
// CA only, the connector's client certificate, the server name. One per
// connector, built again when a Secret changes (the cache is keyed by their
// resourceVersions). A missing Secret or key is a problem to report, named,
// never a value; missing tells it from material that is there and unusable.
func (r *Reconciler) clusterClient(ctx context.Context, c *v1alpha1.TakeCareConnector) (_ *http.Client, problem string, missing bool, _ error) {
	tlsSpec := c.Spec.Cluster.TLS
	ca, problem, err := r.secretKeys(ctx, "cluster.tls.caSecretRef", c.Namespace, tlsSpec.CASecretRef.Name, keyCA)
	if problem != "" || err != nil {
		return nil, problem, problem != "", err
	}
	cert, problem, err := r.secretKeys(ctx, "cluster.tls.clientCertSecretRef", c.Namespace, tlsSpec.ClientCertSecretRef.Name, keyCert, keyKey)
	if problem != "" || err != nil {
		return nil, problem, problem != "", err
	}
	key := fmt.Sprintf("%s|%s|%s|%s", c.UID, ca.ResourceVersion, cert.ResourceVersion, tlsSpec.ServerName)
	r.mu.Lock()
	defer r.mu.Unlock()
	if hc, ok := r.clients[client.ObjectKeyFromObject(c)]; ok && hc.key == key {
		return hc.client, "", false, nil
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca.Data[keyCA]) {
		return nil, fmt.Sprintf("Secret %s/%s: %s holds no PEM certificate", c.Namespace, ca.Name, keyCA), false, nil
	}
	pair, err := tls.X509KeyPair(cert.Data[keyCert], cert.Data[keyKey])
	if err != nil {
		return nil, fmt.Sprintf("Secret %s/%s: %s and %s are not a certificate and its key", c.Namespace, cert.Name, keyCert, keyKey), false, nil
	}
	cfg := httpclient.FromEnv(clusterTimeout)
	cfg.RootCAs, cfg.ClientCertificate, cfg.ServerName = pool, &pair, tlsSpec.ServerName
	hc, err := cfg.New()
	if err != nil {
		return nil, "", false, fmt.Errorf("client of connector %s: %w", c.Name, err)
	}
	if r.clients == nil {
		r.clients = map[types.NamespacedName]cachedClient{}
	}
	r.clients[client.ObjectKeyFromObject(c)] = cachedClient{key: key, client: hc}
	return hc, "", false, nil
}

// cachedClient is a remote cluster's client and what it was built from.
type cachedClient struct {
	key    string
	client *http.Client
}

// secretKeys reads the Secret a field names, which must hold the keys; its
// absence, or a key's, is a problem named for the status.
func (r *Reconciler) secretKeys(ctx context.Context, field, namespace, name string, keys ...string) (*corev1.Secret, string, error) {
	if problem := secretNameProblem(name); problem != "" {
		return nil, field + problem, nil
	}
	var s corev1.Secret
	if err := r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &s); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Sprintf("Secret %s/%s does not exist", namespace, name), nil
		}
		return nil, "", fmt.Errorf("get Secret %s: %w", name, err)
	}
	for _, k := range keys {
		if len(s.Data[k]) == 0 {
			return nil, fmt.Sprintf("Secret %s/%s has no %s", namespace, name, k), nil
		}
	}
	return &s, "", nil
}

// backendTLS is the gateway's TLS to a remote cluster's front: the client
// certificate and the CA from the connector's Secrets, the server name sent
// and verified (the URL's host by default).
// The gateway's API takes no IPv6 address as a server name to send: it is
// then left out, and verified all the same.
func backendTLS(c *v1alpha1.TakeCareConnector, at address) map[string]any {
	name := cmp.Or(c.Spec.Cluster.TLS.ServerName, at.serverName())
	out := map[string]any{
		"mtlsCertificateRef":    []any{map[string]any{keyName: c.Spec.Cluster.TLS.ClientCertSecretRef.Name}},
		"caCertificateRefs":     []any{map[string]any{keyKind: kindSecret, keyName: c.Spec.Cluster.TLS.CASecretRef.Name}},
		"verifySubjectAltNames": []any{name},
	}
	if !strings.Contains(name, ":") {
		out["sni"] = name
	}
	return out
}

// ClusterOf is the cluster a connector reads (ADR 0016 §5): its
// cluster.name, or "" for the unnamed cluster (an add-on, the demo).
func ClusterOf(c *v1alpha1.TakeCareConnector) string {
	if c.Spec.Cluster != nil {
		return c.Spec.Cluster.Name
	}
	return ""
}
