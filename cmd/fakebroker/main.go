// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

// Command fakebroker serves session/v1 from memory, for building and testing the
// CLI without the hosted service (specs/fake-broker.md).
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/lolay/passbroker/internal/fakebroker"
)

const (
	defaultListen = "127.0.0.1:8787"

	exitFailed = 1
	exitUsage  = 3 // as the CLI's (specs/cli.md "Exit codes")
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv("SHELL"), os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// run serves until ctx is done and returns the exit code. shell is the person's,
// which says how the line to export is written.
func run(ctx context.Context, args []string, shell string, stdout, stderr io.Writer) int {
	s, err := parseFlags(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	} else if _, printed := errors.AsType[printedError](err); printed {
		return exitUsage
	} else if err != nil {
		return fail(stderr, exitUsage, err)
	}
	if err := serve(ctx, s, shell, stdout, stderr); err != nil {
		code := exitFailed
		if _, usage := errors.AsType[usageError](err); usage {
			code = exitUsage
		}
		return fail(stderr, code, err)
	}
	return 0
}

// usageError is options that contradict each other.
type usageError struct{ error }

// printedError is one the flag package has already written to stderr.
type printedError struct{ error }

func fail(stderr io.Writer, code int, err error) int {
	_, _ = fmt.Fprintf(stderr, "fakebroker: %v\n", err) // nowhere else to report it
	return code
}

// loopback reports whether address is on this machine only. The fake approves
// without a passkey, and plain HTTP would carry its tokens in the clear.
func loopback(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

// exportLine sets a variable in shell, a path as $SHELL has it. Fish's form
// fails in silence anywhere else: sh and bash run it and set nothing.
func exportLine(shell, name, value string) string {
	if strings.ContainsFunc(value, func(r rune) bool {
		return !strings.ContainsRune("/:.-_[]", r) && !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		value = "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
	}
	if filepath.Base(shell) == "fish" {
		return "set -x " + name + " " + value
	}
	return "export " + name + "=" + value
}

// options is a broker that answers for origins and logs why it answered a 500.
func options(origins []string, stderr io.Writer) fakebroker.Options {
	return fakebroker.Options{Origins: origins, Logger: slog.New(slog.NewTextHandler(stderr, nil))}
}

// listening is where the broker answers, and what to tell the person about it.
type listening struct {
	tls     *tls.Config // nil for plain HTTP
	base    string      // the URL to export
	caPath  string
	ca      []byte // the CA to write to caPath once the broker is built
	origins []string
}

// describe works out the origins for a listener, and with --tls makes the
// certificate that names them. It writes nothing.
func describe(s settings, resolved string) (listening, error) {
	var l listening
	host, _, err := net.SplitHostPort(s.listen)
	if err != nil {
		return l, fmt.Errorf("--listen is not host:port: %w", err)
	}
	resolvedHost, port, err := net.SplitHostPort(resolved)
	if err != nil {
		return l, fmt.Errorf("read the address listened on: %w", err)
	}
	if !s.tls {
		l.base = "http://" + net.JoinHostPort(host, port)
		l.origins = []string{l.base, "http://" + net.JoinHostPort("localhost", port), "http://" + resolved}
		return l, nil
	}

	names, err := certificateNames(host, resolvedHost, s.tlsNames, net.InterfaceAddrs)
	if err != nil {
		return l, err
	}
	server, ca, err := certificate(names, time.Now())
	if err != nil {
		return l, err
	}
	l.ca = ca
	l.tls = &tls.Config{Certificates: []tls.Certificate{server}, MinVersion: tls.VersionTLS12}
	for _, name := range names {
		l.origins = append(l.origins, "https://"+net.JoinHostPort(name, port))
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "localhost" // no URL names every address
	}
	l.base = "https://" + net.JoinHostPort(host, port)
	return l, nil
}

// banner is what the binary prints once it serves.
func (l listening) banner(shell string) string {
	text := fmt.Sprintf("fake broker: no real approval. Serving %s\n%s\n", l.base, exportLine(shell, "PASSBROKER_URL", l.base))
	if l.tls == nil {
		return text
	}
	others := slices.DeleteFunc(slices.Clone(l.origins), func(o string) bool { return o == l.base })
	return text + exportLine(shell, "PASSBROKER_CA_FILE", l.caPath) + "\nalso answers as " + strings.Join(others, " ") + "\n"
}

func serve(ctx context.Context, s settings, shell string, stdout, stderr io.Writer) error {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", s.listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", s.listen, err)
	}
	l, err := describe(s, listener.Addr().String())
	if err != nil {
		return errors.Join(err, listener.Close())
	}
	opts := options(l.origins, stderr)
	chosen := s.broker
	chosen.Origins, chosen.Logger = opts.Origins, opts.Logger
	if s.fakeClock {
		chosen.Clock = fakebroker.NewFakeClock(time.Now())
	}
	broker, err := fakebroker.New(chosen)
	if err != nil {
		return errors.Join(usageError{err}, listener.Close())
	}
	// Last, so a start that fails leaves the CA a running fake's clients trust.
	if l.tls != nil {
		if l.caPath, err = writeCA(s.dir, l.ca); err != nil {
			return errors.Join(err, listener.Close())
		}
	}

	srv := &http.Server{
		Handler:           broker,
		TLSConfig:         l.tls,
		ReadHeaderTimeout: 10 * time.Second,
		// An open event stream ends with ctx, so it doesn't hold Shutdown up.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	served := make(chan error, 1)
	go func() {
		if l.tls != nil {
			served <- srv.ServeTLS(listener, "", "")
			return
		}
		served <- srv.Serve(listener)
	}()
	if _, err := io.WriteString(stdout, l.banner(shell)); err != nil {
		return errors.Join(fmt.Errorf("print the address: %w", err), srv.Close())
	}

	select {
	case err := <-served:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil {
		return fmt.Errorf("shut down: %w", err)
	}
	return nil
}
