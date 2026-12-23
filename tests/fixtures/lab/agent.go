package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"time"
	"uuid"

	"github.com/modelcontextprotocol/go-sdk/auth/extauth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/Bol-F/Aegis/tests/fixtures/issuer"
)

const statusInterval = 2 * time.Second

// runAgent makes one tool call as a lab agent. If a reviewer has to decide, it
// waits and then resumes the same call. It is scripted, so it proves nothing
// about a real model.
func runAgent(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("agent", flag.ContinueOnError)
	gateway := set.String("gateway", "", "origin of the agent interface")
	tokenFile := set.String("token-file", "", "file with the agent's token")
	tool := set.String("tool", "incident.get", "incident.get or incident.close")
	incident := set.String("incident", "INC-1042", "incident to act on")
	version := set.Int("version", 0, "expected version, for a close")
	resolution := set.String("resolution", "resolved", "resolved or duplicate, for a close")
	wait := set.Duration("wait", 5*time.Minute, "how long to wait for a reviewer")
	via := routes{}
	set.Var(via, "connect-to", "public-host:port=container:port, repeatable")
	if err := parse(set, args, stderr, "gateway", "token-file"); err != nil {
		return err
	}
	base, err := origin(*gateway)
	if err != nil {
		return err
	}
	token, err := readSecret(*tokenFile)
	if err != nil {
		return err
	}
	arguments := map[string]any{"incident_id": *incident}
	if *tool == "incident.close" {
		if *version < 1 {
			return fmt.Errorf("%w: a close needs --version", errUsage)
		}
		arguments["expected_version"], arguments["resolution"] = *version, *resolution
	}
	client := via.client()
	body := map[string]any{"integration_id": labTickets, "tool": *tool, "arguments": arguments}
	// The same key marks every attempt as the same call.
	headers := map[string]string{"Authorization": "Bearer " + token, "Idempotency-Key": uuid.New().String()}
	fmt.Fprintf(stdout, "%s %s\n", *tool, *incident)
	a, err := send(ctx, client, http.MethodPost, base+"/v1/calls", body, headers)
	if err != nil {
		return err
	}
	if a.text("state") == "pending" {
		fmt.Fprintf(stdout, "  held for a reviewer, approval %s\n", a.text("approval_id"))
		headers["Aegis-Approval-ID"] = a.text("approval_id")
		if a, err = awaitReview(ctx, client, base, a.text("call_id"), headers, *wait); err != nil {
			return err
		}
		if a.text("state") == "approved" {
			fmt.Fprintln(stdout, "  approved, resuming the call")
			if a, err = send(ctx, client, http.MethodPost, base+"/v1/calls", body, headers); err != nil {
				return err
			}
		}
	}
	return describe(stdout, a)
}

func awaitReview(ctx context.Context, client *http.Client, base, call string, headers map[string]string, limit time.Duration) (answer, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return answer{}, errors.New("nobody decided in time")
		case <-time.After(statusInterval):
		}
		a, err := send(ctx, client, http.MethodGet, base+"/v1/calls/"+call, nil, map[string]string{"Authorization": headers["Authorization"]})
		if err != nil {
			return a, err
		}
		if a.text("state") != "pending" {
			return a, nil
		}
	}
}

func describe(stdout io.Writer, a answer) error {
	state := a.text("state")
	if state == "" {
		state = "refused"
	}
	fmt.Fprintf(stdout, "  %s: %s (HTTP %d, call %s)\n", state, a.text("reason"), a.status, a.text("call_id"))
	if result, ok := a.fields["result"].(map[string]any); ok {
		line, err := json.Marshal(result, json.Deterministic(true))
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "  %s\n", line)
	}
	return nil
}

// runMCP reads one incident with the official MCP SDK, which knows nothing
// about Aegis: it discovers the issuer, gets a token and lists the tools.
func runMCP(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("mcp", flag.ContinueOnError)
	endpoint := set.String("url", "", "MCP endpoint")
	issuerURL := set.String("issuer", "", "only this issuer receives the client secret")
	secretFile := set.String("secret-file", "", "file with the secret of "+issuer.ReaderClientID)
	incident := set.String("incident", "INC-1042", "incident to read")
	via := routes{}
	set.Var(via, "connect-to", "public-host:port=container:port, repeatable")
	if err := parse(set, args, stderr, "url", "issuer", "secret-file"); err != nil {
		return err
	}
	secret, err := readSecret(*secretFile)
	if err != nil {
		return err
	}
	client := via.client()
	auth, err := extauth.NewClientCredentialsHandler(&extauth.ClientCredentialsHandlerConfig{HTTPClient: client, Credentials: &oauthex.ClientCredentials{
		ClientID: issuer.ReaderClientID, ClientSecretAuth: &oauthex.ClientSecretAuth{ClientSecret: secret}, Issuer: *issuerURL}})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "aegis-lab", Version: "1"}, nil).
		Connect(ctx, &mcp.StreamableClientTransport{Endpoint: *endpoint, HTTPClient: client, OAuthHandler: auth}, nil)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer session.Close()
	fmt.Fprintf(stdout, "MCP %s\n", session.InitializeResult().ProtocolVersion)
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		return fmt.Errorf("list the tools: %w", err)
	}
	for _, tool := range list.Tools {
		fmt.Fprintf(stdout, "  tool %s\n", tool.Name)
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "incident.get", Arguments: map[string]any{"incident_id": *incident}})
	if err != nil {
		return fmt.Errorf("read %s: %w", *incident, err)
	}
	word := "read"
	if result.IsError {
		word = "denied"
	}
	for _, part := range result.Content {
		if text, ok := part.(*mcp.TextContent); ok {
			fmt.Fprintf(stdout, "  %s: %s\n", word, text.Text)
		}
	}
	return nil
}
