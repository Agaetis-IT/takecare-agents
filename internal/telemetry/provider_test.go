// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
	"github.com/agaetis-it/takecare-agents/internal/httpclient"
	"github.com/agaetis-it/takecare-agents/internal/httpclient/certtest"
)

// collector counts the OTLP/HTTP trace exports it receives on the default path.
func collector(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	return collectorAt(t, "/v1/traces")
}

// collectorAt counts the OTLP/HTTP trace exports it receives on path.
func collectorAt(t *testing.T, path string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var exports atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == path {
			_, _ = io.Copy(io.Discard, r.Body)
			exports.Add(1)
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv, &exports
}

func spec(endpoint string, perMille int32) v1alpha1.ObservabilitySpec {
	s := v1alpha1.ObservabilitySpec{SamplingPerMille: &perMille}
	if endpoint != "" {
		s.OTLP = &v1alpha1.OTLPSpec{Endpoint: endpoint, Protocol: "http"}
	}
	return s
}

// waitExport waits for the collector to receive at least one export.
func waitExport(t *testing.T, n *atomic.Int32) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if n.Load() >= 1 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the collector received no export")
}

// A tracer obtained once follows every change of exporter: the platform's
// settings may change after the controllers started.
func TestProviderFollowsThePlatform(t *testing.T) {
	ctx := context.Background()
	p := New(httpclient.Config{Timeout: 5 * time.Second})
	tr := p.Tracer("test")

	// Nothing configured: spans are no-ops.
	_, span := tr.Start(ctx, "before")
	if span.SpanContext().IsValid() {
		t.Error("a span before any endpoint must be a no-op")
	}
	span.End()

	first, firstExports := collector(t)
	if err := p.Apply(ctx, spec(first.URL, 1000)); err != nil {
		t.Fatal(err)
	}
	if err := p.Apply(ctx, spec(first.URL, 1000)); err != nil {
		t.Fatal(err)
	}
	_, span = tr.Start(ctx, "first")
	if !span.SpanContext().IsSampled() {
		t.Error("at 1000 per mille every span is sampled")
	}
	span.End()
	if err := p.sdk.ForceFlush(ctx); err != nil {
		t.Fatal(err)
	}
	waitExport(t, firstExports)

	second, secondExports := collector(t)
	if err := p.Apply(ctx, spec(second.URL, 1000)); err != nil {
		t.Fatal(err)
	}
	before := firstExports.Load()
	_, span = tr.Start(ctx, "second")
	span.End()
	if err := p.sdk.ForceFlush(ctx); err != nil {
		t.Fatal(err)
	}
	waitExport(t, secondExports)
	if firstExports.Load() != before {
		t.Error("the first collector received spans after the switch")
	}

	if err := p.Apply(ctx, spec("", 1000)); err != nil {
		t.Fatal(err)
	}
	_, span = tr.Start(ctx, "after")
	if span.SpanContext().IsValid() {
		t.Error("with the endpoint removed, spans must be no-ops again")
	}
	span.End()
	if err := p.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

// The endpoint is a base URL: without a path, the HTTP exporter posts to the
// default path; a declared path is kept.
func TestHTTPExportPath(t *testing.T) {
	tests := []struct {
		name, suffix, path string
	}{
		{"no path", "", "/v1/traces"},
		{"root path", "/", "/v1/traces"},
		{"declared path", "/custom/v1/traces", "/custom/v1/traces"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			p := New(httpclient.Config{Timeout: 5 * time.Second})
			srv, exports := collectorAt(t, tt.path)
			if err := p.Apply(ctx, spec(srv.URL+tt.suffix, 1000)); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = p.Shutdown(ctx) })
			_, span := p.Tracer("test").Start(ctx, "span")
			span.End()
			if err := p.sdk.ForceFlush(ctx); err != nil {
				t.Fatal(err)
			}
			waitExport(t, exports)
		})
	}
}

func TestSamplingIsParentBased(t *testing.T) {
	ctx := context.Background()
	p := New(httpclient.Config{Timeout: 5 * time.Second})
	srv, _ := collector(t)
	if err := p.Apply(ctx, spec(srv.URL, 0)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Shutdown(ctx) })
	tr := p.Tracer("test")
	_, root := tr.Start(ctx, "root")
	if root.SpanContext().IsSampled() {
		t.Error("at 0 per mille no new trace is sampled")
	}
	root.End()
	// A sampled parent (an incoming traceparent with the flag set) is honored.
	parent := trace.ContextWithSpanContext(ctx, trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1}, SpanID: trace.SpanID{1}, TraceFlags: trace.FlagsSampled, Remote: true,
	}))
	_, child := tr.Start(parent, "child")
	if !child.SpanContext().IsSampled() {
		t.Error("a sampled parent must keep its children sampled whatever the ratio")
	}
	child.End()
}

func TestRatio(t *testing.T) {
	for _, tt := range []struct {
		in   *int32
		want float64
	}{{nil, 1}, {new(int32(1000)), 1}, {new(int32(0)), 0}, {new(int32(250)), 0.25}, {new(int32(2000)), 1}} {
		if got := Ratio(tt.in); got != tt.want {
			t.Errorf("Ratio(%v) = %v, want %v", tt.in, got, tt.want)
		}
	}
	bad := New(httpclient.Config{})
	for _, endpoint := range []string{"not a url", "https://someone:hunter@a b/", "https:///v1?key=hunter"} {
		err := bad.Apply(context.Background(), v1alpha1.ObservabilitySpec{OTLP: &v1alpha1.OTLPSpec{Endpoint: endpoint}})
		if err == nil || strings.Contains(err.Error(), endpoint) || strings.Contains(err.Error(), "hunter") {
			t.Errorf("an endpoint without a host must be refused, and not repeated: %v", err)
		}
	}
}

//go:fix inline

// grpcCollector is an OTLP/gRPC trace service behind TLS from a private CA.
type grpcCollector struct {
	coltracepb.UnimplementedTraceServiceServer
	exports atomic.Int32
}

func (c *grpcCollector) Export(context.Context, *coltracepb.ExportTraceServiceRequest) (*coltracepb.ExportTraceServiceResponse, error) {
	c.exports.Add(1)
	return &coltracepb.ExportTraceServiceResponse{}, nil
}

// The default protocol is grpc: a collector with TLS signed by a customer's
// internal CA (the pilot's typical case) is reached only with the bundle.
func TestGRPCExporterTrustsTheCABundle(t *testing.T) {
	caFile, cert := certtest.PrivateCA(t)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	col := &grpcCollector{}
	srv := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})))
	coltracepb.RegisterTraceServiceServer(srv, col)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	endpoint := "https://" + lis.Addr().String()
	grpcSpec := func() v1alpha1.ObservabilitySpec {
		perMille := int32(1000)
		return v1alpha1.ObservabilitySpec{SamplingPerMille: &perMille, OTLP: &v1alpha1.OTLPSpec{Endpoint: endpoint, Protocol: "grpc"}}
	}
	ctx := context.Background()

	t.Run("with the bundle, spans arrive", func(t *testing.T) {
		p := New(httpclient.Config{CAFile: caFile, Timeout: 5 * time.Second})
		if err := p.Apply(ctx, grpcSpec()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = p.Shutdown(ctx) })
		_, span := p.Tracer("test").Start(ctx, "grpc")
		span.End()
		flushCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := p.sdk.ForceFlush(flushCtx); err != nil {
			t.Fatalf("flush: %v", err)
		}
		waitExport(t, &col.exports)
	})

	t.Run("without the bundle, the private CA is refused and nothing arrives", func(t *testing.T) {
		before := col.exports.Load()
		p := New(httpclient.Config{Timeout: 5 * time.Second})
		if err := p.Apply(ctx, grpcSpec()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = p.Shutdown(ctx) })
		_, span := p.Tracer("test").Start(ctx, "grpc-untrusted")
		span.End()
		flushCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if err := p.sdk.ForceFlush(flushCtx); err == nil {
			t.Error("the flush must fail against an unknown CA")
		}
		if col.exports.Load() != before {
			t.Error("spans reached the collector without the CA bundle")
		}
	})
}
