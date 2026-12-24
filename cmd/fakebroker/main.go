// Command fakebroker serves session/v1 from memory, for building and testing the
// CLI without the hosted service (specs/fake-broker.md).
package main

import (
	"context"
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
	"syscall"
	"time"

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
	flags := flag.NewFlagSet("fakebroker", flag.ContinueOnError)
	flags.SetOutput(stderr)
	listen := flags.String("listen", defaultListen, "loopback `address` to serve on")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return exitUsage
	}
	if flags.NArg() > 0 || !loopback(*listen) {
		return fail(stderr, exitUsage, errors.New("--listen must be a loopback address, such as "+defaultListen+", and nothing else is taken"))
	}
	if err := serve(ctx, *listen, shell, stdout, stderr); err != nil {
		return fail(stderr, exitFailed, err)
	}
	return 0
}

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

// exportLine sets PASSBROKER_URL in shell, a path as $SHELL has it. Fish's form
// fails in silence anywhere else: sh and bash run it and set nothing.
func exportLine(shell, base string) string {
	if filepath.Base(shell) == "fish" {
		return "set -x PASSBROKER_URL " + base
	}
	return "export PASSBROKER_URL=" + base
}

// options is a broker that answers for origins and logs why it answered a 500.
func options(origins []string, stderr io.Writer) fakebroker.Options {
	return fakebroker.Options{Origins: origins, Logger: slog.New(slog.NewTextHandler(stderr, nil))}
}

func serve(ctx context.Context, address, shell string, stdout, stderr io.Writer) error {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", address, err)
	}
	host, _, _ := net.SplitHostPort(address) // checked by loopback
	resolved := listener.Addr().String()
	_, port, err := net.SplitHostPort(resolved)
	if err != nil {
		return errors.Join(fmt.Errorf("read the address listened on: %w", err), listener.Close())
	}
	base := "http://" + net.JoinHostPort(host, port)
	broker, err := fakebroker.New(options(
		[]string{base, "http://" + net.JoinHostPort("localhost", port), "http://" + resolved}, stderr))
	if err != nil {
		return errors.Join(err, listener.Close())
	}

	srv := &http.Server{
		Handler:           broker,
		ReadHeaderTimeout: 10 * time.Second,
		// An open event stream ends with ctx, so it doesn't hold Shutdown up.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(listener) }()
	if _, err := fmt.Fprintf(stdout, "fake broker: no real approval. Serving %s\n%s\n", base, exportLine(shell, base)); err != nil {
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
