// Command lab runs the synthetic services of the local lab and the small tools
// that its Compose file needs. It exists for tests and demonstrations only.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

const usage = `usage: lab <mode> [flags]

  tickets   serve the synthetic ticket service
  issuer    serve the synthetic identity provider
  certs     create lab certificates and secret files
  provision register the second agent and publish the lab policy
  agent     make one call as a lab agent, and wait for a reviewer
  load      send a steady mix of reads and denied closes, and report latency
  mcp       read an incident with the official MCP client
  probe     report whether addresses can be reached
  health    check a local HTTP endpoint

Run "lab <mode> --help" for the flags of a mode.
`

// errUsage marks a mistake on the command line. It exits with status 2.
var errUsage = errors.New("invalid command line")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	switch {
	case err == nil || errors.Is(err, flag.ErrHelp):
	case errors.Is(err, errUsage):
		fmt.Fprintln(os.Stderr, "lab:", err)
		os.Exit(2)
	default:
		fmt.Fprintln(os.Stderr, "lab:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return errUsage
	}
	log := slog.New(slog.NewJSONHandler(stdout, nil))
	mode, rest := args[0], args[1:]
	switch mode {
	case "tickets":
		return runTickets(ctx, rest, log, stderr)
	case "issuer":
		return runIssuer(ctx, rest, log, stderr)
	case "certs":
		return runCerts(rest, stdout, stderr)
	case "provision":
		return runProvision(ctx, rest, stdout, stderr)
	case "agent":
		return runAgent(ctx, rest, stdout, stderr)
	case "load":
		return runLoad(ctx, rest, stdout, stderr)
	case "mcp":
		return runMCP(ctx, rest, stdout, stderr)
	case "probe":
		return runProbe(ctx, rest, stdout, stderr)
	case "health":
		return runHealth(ctx, rest, stderr)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return nil
	default:
		fmt.Fprint(stderr, usage)
		return fmt.Errorf("%w: unknown mode %q", errUsage, mode)
	}
}

// parse reads the flags of one mode and requires the named ones.
func parse(set *flag.FlagSet, args []string, stderr io.Writer, required ...string) error {
	set.SetOutput(stderr)
	if err := set.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	if set.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, set.Arg(0))
	}
	var missing []string
	for _, name := range required {
		if f := set.Lookup(name); f.Value.String() == "" {
			missing = append(missing, "--"+name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: %s needs %s", errUsage, set.Name(), strings.Join(missing, ", "))
	}
	return nil
}

// values collects a flag that may be repeated.
type values []string

func (v *values) String() string { return strings.Join(*v, ",") }

func (v *values) Set(s string) error {
	if s == "" {
		return errors.New("empty value")
	}
	*v = append(*v, s)
	return nil
}

// readSecret returns the content of a small secret file without its line end.
// Errors name the file and never its content.
func readSecret(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("read secret file: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return "", fmt.Errorf("read secret file: %w", err)
	}
	secret := strings.TrimRight(string(data), "\r\n")
	if secret == "" || len(data) > 4096 || strings.ContainsAny(secret, " \t\r\n\x00") {
		return "", fmt.Errorf("secret file %s must hold one value on one line", path)
	}
	return secret, nil
}
