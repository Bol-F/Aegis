package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const (
	resolverAgent = "resolver-bot"
	triageAgent   = "triage-bot"
	labTickets    = "lab-tickets"
	// A new token replaces one that would expire during a working day.
	minTokenLife = 10 * time.Hour
)

// runProvision completes the lab through the public management interface, as an
// operator would: it registers resolver-bot, and it publishes the policy that
// lets both agents read and holds each close for a reviewer.
func runProvision(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("provision", flag.ContinueOnError)
	base := set.String("console", "", "origin of the management interface")
	operator := set.String("operator", "lab-operator", "account that makes the changes")
	owner := set.String("owner", "Lab Owner", "display name of the agent's owner")
	tokenFile := set.String("token-file", "", "file for the token of "+resolverAgent)
	via := routes{}
	set.Var(via, "connect-to", "public-host:port=container:port, repeatable")
	if err := parse(set, args, stderr, "console", "token-file"); err != nil {
		return err
	}
	address, err := origin(*base)
	if err != nil {
		return err
	}
	c, err := signIn(ctx, via.client(), address, *operator)
	if err != nil {
		return err
	}
	resolver, err := c.resolver(ctx, *owner, *tokenFile, stdout)
	if err != nil {
		return err
	}
	return c.labPolicy(ctx, resolver, stdout)
}

// resolver registers the agent or renews its token, and returns the agent's ID.
func (c *console) resolver(ctx context.Context, owner, tokenFile string, stdout io.Writer) (string, error) {
	agent, err := c.find(ctx, "/api/v1/agents", "name", resolverAgent)
	if err != nil {
		return "", err
	}
	if agent == nil {
		person, err := c.find(ctx, "/api/v1/people", "display_name", owner)
		if err != nil {
			return "", err
		}
		if person == nil {
			return "", fmt.Errorf("no person is named %s", owner)
		}
		a, err := c.must(ctx, http.StatusCreated, http.MethodPost, "/api/v1/agents", map[string]any{"name": resolverAgent, "owner_id": person["id"]}, "")
		if err != nil {
			return "", err
		}
		agent, _ = a.fields["agent"].(map[string]any)
		id, _ := agent["id"].(string)
		fmt.Fprintf(stdout, "registered %s for %s\n", resolverAgent, owner)
		return id, saveToken(tokenFile, a.text("token"))
	}
	id, _ := agent["id"].(string)
	if _, err := readSecret(tokenFile); err == nil && lasts(agent, time.Now().Add(minTokenLife)) {
		fmt.Fprintf(stdout, "%s is registered and its token is valid\n", resolverAgent)
		return id, nil
	}
	etag, _ := agent["etag"].(string)
	a, err := c.must(ctx, http.StatusOK, http.MethodPost, "/api/v1/agents/"+id+"/rotate", map[string]any{}, etag)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(stdout, "renewed the token of %s\n", resolverAgent)
	return id, saveToken(tokenFile, a.text("token"))
}

func lasts(agent map[string]any, until time.Time) bool {
	credentials, _ := agent["credentials"].([]any)
	for _, item := range credentials {
		m, _ := item.(map[string]any)
		text, _ := m["expires_at"].(string)
		if at, err := time.Parse(time.RFC3339, text); err == nil && m["state"] == "active" && at.After(until) {
			return true
		}
	}
	return false
}

// saveToken replaces the file in one step.
func saveToken(path, token string) error {
	if token == "" {
		return errors.New("the response holds no token")
	}
	partial := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".partial")
	if err := os.Remove(partial); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("replace the token file: %w", err)
	}
	if err := writeFile(partial, []byte(token+"\n")); err != nil {
		return err
	}
	if err := os.Rename(partial, path); err != nil {
		return fmt.Errorf("replace the token file: %w", err)
	}
	return nil
}

// labPolicy replaces the seeded policy only. Later changes by a person stay.
func (c *console) labPolicy(ctx context.Context, resolver string, stdout io.Writer) error {
	active, err := c.must(ctx, http.StatusOK, http.MethodGet, "/api/v1/policies/active", nil, "")
	if err != nil {
		return err
	}
	if active.text("revision") != "p1" {
		fmt.Fprintf(stdout, "policy %s is active and was left unchanged\n", active.text("revision"))
		return nil
	}
	triage, err := c.find(ctx, "/api/v1/agents", "name", triageAgent)
	if err != nil {
		return err
	}
	tickets, err := c.find(ctx, "/api/v1/integrations", "id", labTickets)
	if err != nil {
		return err
	}
	if triage == nil || tickets == nil {
		return errors.New("the lab was not seeded")
	}
	rule := func(id string, agent any, tool, effect, reason string) map[string]any {
		return map[string]any{"id": id, "kind": "exact", "agent_id": agent, "integration_id": tickets["uuid"], "tool": tool, "effect": effect, "reason": reason}
	}
	document := map[string]any{"schema": "policy/v1", "id": "lab-policy", "rules": []any{
		rule("block-close", triage["id"], "incident.close", "deny", "close_forbidden"),
		rule("allow-triage-read", triage["id"], "incident.get", "allow", "read_allowed"),
		rule("allow-resolver-read", resolver, "incident.get", "allow", "read_allowed"),
		rule("review-close", resolver, "incident.close", "require_approval", "close_needs_review"),
	}}
	published, err := c.must(ctx, http.StatusCreated, http.MethodPost, "/api/v1/policies", map[string]any{"document": document}, active.text("etag"))
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "published policy %s\n", published.text("revision"))
	return nil
}
