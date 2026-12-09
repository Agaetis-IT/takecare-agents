// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Command fake-slack is the end-to-end tests' Slack (spec 04). Test only:
// its image is built for the e2e and the chart smoke, never released. See
// test/fakeslack.
//
// With --customer-header it is instead the smoke's customer MCP server
// (spec 05): /mcp behind that header, whose value is read from
// --customer-key-file, served in plain HTTP on --listen and over TLS on
// --customer-tls-listen with --customer-tls-cert and --customer-tls-key
// (a leaf signed by a CA: the gateway refuses a self-signed certificate
// used as the server's own).
//
// With --rope-jwks-file it is instead the smoke's Rope stub (spec 16 §14):
// the test issuer's JWKS at /jwks.json and, at /rope/, what reached the
// operator's place behind the Rope Gateway, on --listen. With
// --rope-tls-cert and --rope-tls-key too, it serves them over TLS: the
// Guide's bench's test issuer, whose JWKS host has a certificate of a
// private CA (hack/bench-guide.sh).
//
// With --addon-tools it is instead the Pisteur bench's add-on (spec 17
// §13): an MCP server at /mcp on --listen whose tools, named by the flag,
// all say they only read (hack/pisteur-bench.sh).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/agaetis-it/takecare-agents/test/fakeslack"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		slog.Error("fake-slack stopped", "error", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("fake-slack", flag.ContinueOnError)
	tokenFile := fs.String("token-file", "/token/token", "File holding the only bearer token accepted.")
	listen := fs.String("listen", ":8080", "Address to serve on.")
	customerHeader := fs.String("customer-header", "", "Serve the smoke's customer MCP server behind this header instead of Slack.")
	customerKeyFile := fs.String("customer-key-file", "/key/key", "File holding the customer header's expected value.")
	customerTLSListen := fs.String("customer-tls-listen", ":8443", "Address of the customer server's TLS listener.")
	customerTLSCert := fs.String("customer-tls-cert", "/tls/tls.crt", "The customer server's certificate.")
	customerTLSKey := fs.String("customer-tls-key", "/tls/tls.key", "The customer server's private key.")
	ropeJWKSFile := fs.String("rope-jwks-file", "", "Serve the smoke's Rope stub with this JWKS instead of Slack.")
	ropeTLSCert := fs.String("rope-tls-cert", "", "With --rope-jwks-file, serve over TLS with this certificate.")
	ropeTLSKey := fs.String("rope-tls-key", "", "With --rope-jwks-file, serve over TLS with this private key.")
	addonTools := fs.String("addon-tools", "", "Serve the Pisteur bench's add-on instead of Slack: an MCP server listing these tools, comma-separated, each annotated read-only.")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("parse flags: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if *ropeJWKSFile != "" {
		if (*ropeTLSCert == "") != (*ropeTLSKey == "") {
			return errors.New("--rope-tls-cert and --rope-tls-key go together")
		}
		rope := &fakeslack.Rope{JWKSFile: *ropeJWKSFile}
		server := &http.Server{Addr: *listen, Handler: rope.Handler(), ReadHeaderTimeout: 10 * time.Second}
		if *ropeTLSCert != "" {
			return serveTLS(ctx, server, *ropeTLSCert, *ropeTLSKey)
		}
		return serve(ctx, server, nil)
	}
	if *addonTools != "" {
		addon := &fakeslack.Addon{Tools: strings.Split(*addonTools, ",")}
		return serve(ctx, &http.Server{Addr: *listen, Handler: addon.Handler(), ReadHeaderTimeout: 10 * time.Second}, nil)
	}
	if *customerHeader != "" {
		customer := &fakeslack.Customer{Header: *customerHeader, KeyFile: *customerKeyFile, Logger: slog.Default()}
		tlsServer := &http.Server{Addr: *customerTLSListen, Handler: customer.Handler(), ReadHeaderTimeout: 10 * time.Second}
		errs := make(chan error, 1)
		go func() { errs <- tlsServer.ListenAndServeTLS(*customerTLSCert, *customerTLSKey) }()
		defer func() { _ = tlsServer.Close() }()
		return serve(ctx, &http.Server{Addr: *listen, Handler: customer.Handler(), ReadHeaderTimeout: 10 * time.Second}, errs)
	}
	token, err := os.ReadFile(*tokenFile) //nolint:gosec // the token file mounted from a Secret
	if err != nil {
		return fmt.Errorf("read the token: %w", err)
	}
	srv := &fakeslack.Server{Token: strings.TrimSpace(string(token))}
	return serve(ctx, &http.Server{Addr: *listen, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}, nil)
}

// serveTLS runs server over TLS until ctx ends.
func serveTLS(ctx context.Context, server *http.Server, cert, key string) error {
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	if err := server.ListenAndServeTLS(cert, key); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// serve runs server until ctx ends, or until errs (another listener's)
// reports a failure.
func serve(ctx context.Context, server *http.Server, errs <-chan error) error {
	go func() {
		select {
		case <-ctx.Done():
		case err := <-errs:
			slog.Error("listener stopped", "error", err)
		}
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
