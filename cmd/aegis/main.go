// Command aegis is the gateway and its one-off maintenance modes.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
)

// version is shown to MCP clients.
const version = "0.1.0"

const usage = `usage: aegis <mode> [flags]

  init         create the secret files for a new installation
  migrate      apply database migrations (owner role)
  seed         create or check the first configuration (owner role)
  admin        change people, roles and integrations, publish a stored policy again or end a freeze offline (owner role)
  serve        run the agent and management listeners
  export       write the evidence ledger as JSON Lines (export role)
  verify       check an export offline
  checkpoint   verify a running installation and report the result
  notify       send a test message to the chat for new reviews
  healthcheck  query the local readiness probe
`

// exitError carries a documented process exit code.
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }

// quiet replaces every message of the standard logger. Its HTTP client puts
// raw text of a target into some of them.
type quiet struct{ log *slog.Logger }

func (q quiet) Write(p []byte) (int, error) {
	q.log.Warn("the standard library reported a problem with a connection")
	return len(p), nil
}

func init() {
	log.SetFlags(0)
	log.SetOutput(quiet{logger()})
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:])
	stop()
	if err == nil {
		return
	}
	fmt.Fprintln(os.Stderr, "aegis:", err)
	if e, ok := errors.AsType[*exitError](err); ok {
		os.Exit(e.code)
	}
	os.Exit(1)
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	mode, args := args[0], args[1:]
	switch mode {
	case "init":
		return runInit(args)
	case "migrate":
		return runMigrate(ctx, args)
	case "seed":
		return runSeed(ctx, args)
	case "admin":
		return runAdmin(ctx, args)
	case "serve":
		return runServe(ctx, args)
	case "export":
		return runExport(ctx, args)
	case "verify":
		return runVerify(args)
	case "checkpoint":
		return runCheckpoint(ctx, args)
	case "notify":
		return runNotify(ctx, args)
	case "healthcheck":
		return runHealthcheck(ctx, args)
	default:
		return errors.New(usage)
	}
}

func logger() *slog.Logger { return slog.New(slog.NewJSONHandler(os.Stderr, nil)) }
