// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/agaetis-it/takecare-agents/internal/fakeforge"
)

// modeForge runs the fake forge instead of the application.
const modeForge = "forge"

// runForge serves the fake forge over HTTPS until SIGTERM.
func runForge() error {
	required := func(name string) (string, error) {
		v := os.Getenv(name)
		if v == "" {
			return "", fmt.Errorf("MODE=forge needs %s", name)
		}
		return v, nil
	}
	var vals [4]string
	for i, name := range []string{"FORGE_URL", "TLS_CERT_FILE", "TLS_KEY_FILE", "TOKENS_DIR"} {
		v, err := required(name)
		if err != nil {
			return err
		}
		vals[i] = v
	}
	tokens, err := readTokens(vals[3])
	if err != nil {
		return err
	}
	cert, err := tls.LoadX509KeyPair(vals[1], vals[2])
	if err != nil {
		return fmt.Errorf("load the forge's certificate: %w", err)
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	forge, err := fakeforge.New(fakeforge.Config{URL: vals[0], Tokens: tokens, Log: log})
	if err != nil {
		return err
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8443"
	}
	server := &http.Server{
		Addr: ":" + port, Handler: forge.Handler(), ReadHeaderTimeout: 10 * time.Second,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	log.Info("fake forge serving", "url", vals[0], "head", forge.Head(), "repositories", len(fakeforge.Repositories))
	if err := server.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// readTokens reads each repository's token from the file named after its
// key; a missing one is an error, never a forge that accepts any token.
func readTokens(dir string) (map[string]string, error) {
	out := map[string]string{}
	for _, r := range fakeforge.Repositories {
		raw, err := os.ReadFile(filepath.Join(dir, r.TokenKey)) //nolint:gosec // G304: the mounted Secret's directory
		if err != nil {
			return nil, fmt.Errorf("the token of %s %s: %w", r.Forge, r.Path, err)
		}
		if out[r.TokenKey] = strings.TrimSpace(string(raw)); out[r.TokenKey] == "" {
			return nil, fmt.Errorf("the token of %s %s is empty", r.Forge, r.Path)
		}
	}
	return out, nil
}
