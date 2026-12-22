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
	"strings"
	"time"

	"github.com/Bol-F/Aegis/tests/fixtures/issuer"
	"github.com/Bol-F/Aegis/tests/fixtures/tickets"
)

const (
	shutdownGrace = 5 * time.Second
	maxFaultHold  = 5 * time.Minute
)

func runTickets(ctx context.Context, args []string, log *slog.Logger, stderr io.Writer) error {
	set := flag.NewFlagSet("tickets", flag.ContinueOnError)
	listen := set.String("listen", "", "address of the TLS API, for example :8443")
	humanListen := set.String("human-listen", "", "address of the plain HTTP pages and lab controls")
	certFile := set.String("tls-cert", "", "certificate file of the API")
	keyFile := set.String("tls-key", "", "private key file of the API")
	readFile := set.String("read-token-file", "", "file with the read credential")
	writeFile := set.String("write-token-file", "", "file with the write credential")
	hold := set.Duration("fault-hold", 10*time.Second, "how long the timeout fault holds a request")
	redirect := set.String("redirect-url", "", "target of the redirect fault (default an unresolvable name)")
	var hosts values
	set.Var(&hosts, "human-host", "Host `header` that the pages accept, for example localhost:9443, repeatable (default localhost and 127.0.0.1 with the listen port)")
	if err := parse(set, args, stderr, "listen", "human-listen", "tls-cert", "tls-key", "read-token-file", "write-token-file"); err != nil {
		return err
	}
	if *hold <= 0 || *hold > maxFaultHold {
		return fmt.Errorf("%w: --fault-hold must be between 0 and %s", errUsage, maxFaultHold)
	}
	readToken, err := readSecret(*readFile)
	if err != nil {
		return err
	}
	writeToken, err := readSecret(*writeFile)
	if err != nil {
		return err
	}
	certificate, err := tls.LoadX509KeyPair(*certFile, *keyFile)
	if err != nil {
		return fmt.Errorf("load the API certificate: %w", err)
	}
	service, err := tickets.New(tickets.Options{
		ReadToken: readToken, WriteToken: writeToken, FaultHold: *hold, RedirectURL: *redirect, HumanHosts: hosts, Logger: log,
	})
	if err != nil {
		return err
	}
	api := newServer(service.API(), log, *hold)
	api.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{certificate}}
	return serve(ctx, log,
		endpoint{"tickets api", *listen, api},
		endpoint{"tickets pages", *humanListen, newServer(service.Human(), log, 0)})
}

func runIssuer(ctx context.Context, args []string, log *slog.Logger, stderr io.Writer) error {
	set := flag.NewFlagSet("issuer", flag.ContinueOnError)
	listen := set.String("listen", "", "address to serve on, for example :9090")
	issuerURL := set.String("issuer-url", "", "issuer identifier that browsers and Aegis both use")
	consoleFile := set.String("console-secret-file", "", "file with the secret of "+issuer.ConsoleClientID)
	readerFile := set.String("mcp-secret-file", "", "file with the secret of "+issuer.ReaderClientID)
	strangerFile := set.String("stranger-secret-file", "", "file with the secret of "+issuer.StrangerClientID)
	lifetime := set.Duration("access-ttl", 10*time.Minute, "lifetime of access tokens")
	var redirects, resources, methods values
	set.Var(&redirects, "redirect-uri", "exact callback of the console, repeatable")
	set.Var(&resources, "resource", "RFC 8707 resource that machine clients may name, repeatable")
	set.Var(&methods, "amr", "authentication methods of one person, for example lab-operator=pwd, repeatable")
	if err := parse(set, args, stderr, "listen", "issuer-url", "redirect-uri", "resource",
		"console-secret-file", "mcp-secret-file", "stranger-secret-file"); err != nil {
		return err
	}
	if *lifetime < time.Second {
		return fmt.Errorf("%w: --access-ttl must be at least one second", errUsage)
	}
	var secrets [3]string
	for n, file := range []string{*consoleFile, *readerFile, *strangerFile} {
		secret, err := readSecret(file)
		if err != nil {
			return err
		}
		secrets[n] = secret
	}
	service, err := issuer.New(issuer.Options{
		IssuerURL: *issuerURL,
		Clients: []issuer.Client{
			issuer.ConsoleClient(secrets[0], redirects...),
			issuer.MachineClient(issuer.ReaderClientID, secrets[1]),
			issuer.MachineClient(issuer.StrangerClientID, secrets[2]),
		},
		Resources: resources,
		AccessTTL: *lifetime,
		Logger:    log,
	})
	if err != nil {
		return err
	}
	for _, entry := range methods {
		subject, list, ok := strings.Cut(entry, "=")
		if !ok {
			return fmt.Errorf("%w: --amr needs subject=method[,method]", errUsage)
		}
		if err := service.SetAMR(subject, strings.FieldsFunc(list, func(r rune) bool { return r == ',' })...); err != nil {
			return err
		}
	}
	return serve(ctx, log, endpoint{"issuer", *listen, newServer(service.Handler(), log, 0)})
}

type endpoint struct {
	name    string
	address string
	server  *http.Server
}

// newServer bounds every phase of a request. hold extends the write timeout for
// a handler that waits on purpose.
func newServer(handler http.Handler, log *slog.Logger, hold time.Duration) *http.Server {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true) // A dropped connection then affects one request only.
	return &http.Server{
		Handler:           handler,
		Protocols:         protocols,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      hold + 15*time.Second,
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}

// serve opens every listener before it accepts requests, and stops all servers
// when the context ends or one of them fails.
func serve(ctx context.Context, log *slog.Logger, endpoints ...endpoint) error {
	listeners := make([]net.Listener, 0, len(endpoints))
	for _, e := range endpoints {
		l, err := new(net.ListenConfig).Listen(ctx, "tcp", e.address)
		if err != nil {
			for _, open := range listeners {
				open.Close()
			}
			return fmt.Errorf("listen for %s: %w", e.name, err)
		}
		listeners = append(listeners, l)
	}
	failed := make(chan error, len(endpoints))
	for n, e := range endpoints {
		log.Info("listening", "service", e.name, "address", listeners[n].Addr().String())
		go func() {
			var err error
			if e.server.TLSConfig != nil {
				err = e.server.ServeTLS(listeners[n], "", "")
			} else {
				err = e.server.Serve(listeners[n])
			}
			if !errors.Is(err, http.ErrServerClosed) {
				failed <- fmt.Errorf("serve %s: %w", e.name, err)
			}
		}()
	}
	var cause error
	select {
	case <-ctx.Done():
	case cause = <-failed:
	}
	log.Info("stopping")
	grace, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
	defer cancel()
	for _, e := range endpoints {
		if err := e.server.Shutdown(grace); err != nil {
			e.server.Close() // A held request outlived the grace period.
		}
	}
	return cause
}
