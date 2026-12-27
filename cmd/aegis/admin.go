package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"uuid"

	"github.com/Bol-F/Aegis/internal/connectors"
	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/manage"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/policy"
	"github.com/Bol-F/Aegis/internal/policy/rules"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/postgres"
	"github.com/Bol-F/Aegis/internal/strict"
)

const adminUsage = `usage: aegis admin apply --file <changes.json> [--config <aegis.json>]
       aegis admin publish --revision <p7> [--replaces <p9> --publisher <person>] [--config <aegis.json>]
       aegis admin recover (--head <head.json> | --without-head) [--confirm <event>] [--config <aegis.json>]
       aegis admin unfreeze [--config <aegis.json>]
       aegis admin repair --seq <event> --from <export> --keep <new file> [--config <aegis.json>]
       aegis admin trim [--keep-days <days>] [--archive <export> [--confirm <event>]] [--config <aegis.json>]
       aegis admin rotate (--signing-key <file> | --binding-key <file>) [--config <aegis.json>]

  apply     bring people, roles, integrations and OAuth clients to the state in the file
  publish   show what a stored policy revision would change, and with --replaces make it active again
  recover   after every restore from a backup: show, and with --confirm end, all authority in the copy
  unfreeze  reopen dispatch after the verifier has confirmed the ledger again
  repair    put the signed original of one damaged event back, from an earlier export
  trim      show which old events may go, check their archive, and with --confirm remove them from the database
  rotate    hand over to a new audit signing key or action binding key while every gateway is stopped

These changes need the database owner and the signing key, and apply also needs
the action binding key. Run them offline.`

func runAdmin(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return &exitError{2, errors.New(adminUsage)}
	}
	switch args[0] {
	case "apply":
		return runApply(ctx, args[1:])
	case "publish":
		return runPublish(ctx, args[1:])
	case "recover":
		return runRecover(ctx, args[1:])
	case "repair":
		return runRepair(ctx, args[1:])
	case "trim":
		return runTrim(ctx, args[1:])
	case "rotate":
		return runRotate(ctx, args[1:])
	case "unfreeze":
		return runUnfreeze(ctx, args[1:])
	default:
		return &exitError{2, errors.New(adminUsage)}
	}
}

// changesFile is the reviewed input of admin apply.
type changesFile struct {
	People []struct {
		Slug        string   `json:"slug"`
		DisplayName string   `json:"display_name"`
		Issuer      string   `json:"issuer"`
		Subject     string   `json:"subject"`
		Status      string   `json:"status"`
		Roles       []string `json:"roles"`
	} `json:"people"`
	Integrations []struct {
		Slug            string `json:"slug"`
		Connector       string `json:"connector"`
		TargetRef       string `json:"target_ref"`
		TargetLabel     string `json:"target_label"`
		ReadCredential  string `json:"read_credential"`
		WriteCredential string `json:"write_credential"`
	} `json:"integrations"`
	Workloads []struct {
		Issuer   string `json:"issuer"`
		ClientID string `json:"client_id"`
		Agent    string `json:"agent"`
		Status   string `json:"status"`
	} `json:"workloads"`
}

var (
	slugFormat = regexp.MustCompile(`^[a-z][a-z0-9-]{1,62}$`)
	roleNames  = []string{"analyst", "developer", "reviewer", "operator"}
)

func (f changesFile) check(c Config, catalog *connectors.Catalog) (postgres.Changes, error) {
	var out postgres.Changes
	for _, p := range f.People {
		if !slugFormat.MatchString(p.Slug) || p.DisplayName == "" || len(p.DisplayName) > 80 || (p.Status != "active" && p.Status != "disabled") || (p.Issuer == "") != (p.Subject == "") {
			return out, fmt.Errorf("person %q needs a slug, a display name, a status and both or neither of issuer and subject", p.Slug)
		}
		if c.OIDC != nil && p.Status == "active" && p.Issuer != "" && p.Issuer != c.OIDC.Issuer {
			return out, fmt.Errorf("person %s cannot sign in, because the issuer is not the one in the configuration", p.Slug)
		}
		for i, r := range p.Roles {
			if !slices.Contains(roleNames, r) || slices.Contains(p.Roles[:i], r) {
				return out, fmt.Errorf("person %s has an unknown or repeated role", p.Slug)
			}
		}
		// Whoever configures access must not also approve its use.
		if slices.Contains(p.Roles, "operator") && slices.Contains(p.Roles, "reviewer") {
			return out, fmt.Errorf("person %s cannot be both operator and reviewer", p.Slug)
		}
		out.People = append(out.People, postgres.PersonState{Slug: p.Slug, DisplayName: p.DisplayName, Issuer: p.Issuer, Subject: p.Subject, Active: p.Status == "active", Roles: p.Roles})
	}
	for _, i := range f.Integrations {
		if !slugFormat.MatchString(i.Slug) || i.TargetRef == "" || i.TargetLabel == "" || !catalog.Knows(i.Connector) {
			return out, fmt.Errorf("integration %q needs a slug, a target, a label and a known connector", i.Slug)
		}
		if t, configured := c.Targets[i.TargetRef]; configured && i.Connector != connectors.DisabledKind {
			if err := catalog.Fits(i.Connector, t.Connector, t.Settings); err != nil {
				return out, fmt.Errorf("integration %s cannot use target %s: %w", i.Slug, i.TargetRef, err)
			}
		}
		if i.ReadCredential != "" && i.ReadCredential == i.WriteCredential {
			return out, fmt.Errorf("integration %s must use different read and write credentials", i.Slug)
		}
		out.Integrations = append(out.Integrations, postgres.IntegrationState{Slug: i.Slug, Connector: i.Connector, TargetRef: i.TargetRef, TargetLabel: i.TargetLabel,
			ReadCredential: i.ReadCredential, WriteCredential: i.WriteCredential, CatalogDigest: catalog.Digest(i.Connector), NoTools: len(catalog.Offers(i.Connector)) == 0})
	}
	for _, w := range f.Workloads {
		if c.MCP == nil || w.Issuer != c.MCP.Issuer {
			return out, fmt.Errorf("client %q must use the issuer that mcp names in the configuration", w.ClientID)
		}
		if w.ClientID == "" || len(w.ClientID) > 255 || !slugFormat.MatchString(w.Agent) || (w.Status != "active" && w.Status != "revoked") {
			return out, fmt.Errorf("client %q needs an agent and the status active or revoked", w.ClientID)
		}
		out.Workloads = append(out.Workloads, postgres.WorkloadState{Issuer: w.Issuer, ClientID: w.ClientID, Agent: w.Agent, Active: w.Status == "active"})
	}
	return out, nil
}

func runApply(ctx context.Context, args []string) error {
	var path, config string
	if err := flags("admin apply", args, func(fs *flag.FlagSet) {
		fs.StringVar(&config, "config", "/etc/aegis/aegis.json", "configuration file")
		fs.StringVar(&path, "file", "", "file with the desired records")
	}); err != nil {
		return err
	}
	c, err := loadConfig(config)
	if err != nil {
		return err
	}
	done, err := apply(ctx, c, path)
	if err != nil {
		return err
	}
	for _, line := range done {
		fmt.Println(line)
	}
	fmt.Printf("%d changes\n", len(done))
	return nil
}

func apply(ctx context.Context, c Config, path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("the changes file is not readable")
	}
	var file changesFile
	if err := strict.Decode(data, &file); err != nil {
		return nil, fmt.Errorf("changes file: %w", err)
	}
	catalog, err := c.catalog()
	if err != nil {
		return nil, err
	}
	changes, err := file.check(c, catalog)
	if err != nil {
		return nil, err
	}
	key, err := c.key(fileBindingKey)
	if err != nil {
		return nil, err
	}
	changes.BindingKeyID = evidence.KeyID(key)
	changes.Identify = func(issuer, subject string) string { return identityDigest(key, issuer, subject) }
	store, writer, closeDB, err := c.owner(ctx)
	if err != nil {
		return nil, err
	}
	defer closeDB()
	ctx, cancel := context.WithTimeout(ctx, maintenanceTimeout)
	defer cancel()
	return store.Apply(ctx, changes, writer.Append)
}

// runPublish is the way back to an earlier policy if the console cannot be used,
// for example because the release before cannot evaluate the active policy.
func runPublish(ctx context.Context, args []string) error {
	var in publication
	var config string
	if err := flags("admin publish", args, func(fs *flag.FlagSet) {
		fs.StringVar(&config, "config", "/etc/aegis/aegis.json", "configuration file")
		fs.StringVar(&in.revision, "revision", "", "stored policy revision, for example p7")
		fs.StringVar(&in.replaces, "replaces", "", "active revision that it replaces, for example p9; without it nothing changes and the differences are shown")
		fs.StringVar(&in.publisher, "publisher", "", "operator who answers for the policy and cannot vote on its reviews")
	}); err != nil {
		return err
	}
	c, err := loadConfig(config)
	if err != nil {
		return err
	}
	lines, err := publishAgain(ctx, c, in)
	for _, line := range lines {
		fmt.Println(line)
	}
	return err
}

// publication names a stored policy revision, the active one that it replaces
// and the operator who answers for it.
type publication struct{ revision, replaces, publisher string }

// revisionNumber reads a label in its only spelling.
func revisionNumber(flag, label string) (int, error) {
	n, err := strconv.Atoi(strings.TrimPrefix(label, "p"))
	if err != nil || n < 1 || model.RevisionLabel(n) != label {
		return 0, &exitError{2, fmt.Errorf("--%s needs a policy revision, for example p7", flag)}
	}
	return n, nil
}

// publishAgain compares a stored revision with the active one and says what
// changes, also when it publishes. It publishes only if the caller names the
// revision that is active, so nobody published in between.
func publishAgain(ctx context.Context, c Config, in publication) ([]string, error) {
	n, err := revisionNumber("revision", in.revision)
	if err != nil {
		return nil, err
	}
	replaces := 0
	if in.replaces != "" {
		if replaces, err = revisionNumber("replaces", in.replaces); err != nil {
			return nil, err
		}
		if in.publisher == "" {
			return nil, &exitError{2, errors.New("--publisher needs the operator who answers for the policy")}
		}
	}
	catalog, err := c.catalog()
	if err != nil {
		return nil, err
	}
	tools, err := manage.PolicyTools(catalog)
	if err != nil {
		return nil, err
	}
	store, writer, closeDB, err := c.owner(ctx)
	if err != nil {
		return nil, err
	}
	defer closeDB()
	ctx, cancel := context.WithTimeout(ctx, maintenanceTimeout)
	defer cancel()
	found, err := store.Revisions(ctx, n)
	if err != nil {
		return nil, err
	}
	unchanged := func(active int) []string {
		return []string{model.RevisionLabel(active) + " is active and has the same content, nothing was changed"}
	}
	overtaken := func(e *postgres.NotActiveError) error {
		return fmt.Errorf("%w. Run it without --replaces to see the difference to %s", e, model.RevisionLabel(e.Active))
	}
	active := model.RevisionLabel(found.Active.Revision)
	next, version, err := usable(found, tools)
	switch {
	case err != nil:
		return nil, err
	case found.Same():
		return unchanged(found.Active.Revision), nil
	case replaces != 0 && replaces != found.Active.Revision:
		return nil, overtaken(&postgres.NotActiveError{Active: found.Active.Revision, Expected: replaces})
	}
	changes, stored := differences(found, next, tools), fmt.Sprintf("%s (%s)", in.revision, version)
	if replaces == 0 {
		lines := append([]string{fmt.Sprintf("%s is active. With the content of %s these decisions change:", active, stored)}, changes...)
		return append(lines, "every open review and every unused approval ends as well",
			fmt.Sprintf("nothing was changed, publish with --replaces %s --publisher <operator>", active)), nil
	}
	now, err := store.Republish(ctx, postgres.Republication{Revision: n, Replaces: replaces, Publisher: in.publisher}, writer.Append)
	if e, ok := errors.AsType[*postgres.NotActiveError](err); ok {
		return nil, overtaken(e)
	}
	switch {
	case errors.Is(err, postgres.ErrUnchanged):
		return unchanged(now), nil
	case errors.Is(err, ports.ErrCommitUncertain):
		return nil, fmt.Errorf("%w, run the command again: it changes nothing if %s was published", err, in.revision)
	case err != nil:
		return nil, err
	}
	lines := append([]string{fmt.Sprintf("%s is active with the content of %s and replaces %s. These decisions changed:", model.RevisionLabel(now), stored, active)}, changes...)
	return append(lines, "every open review and every unused approval ended as well"), nil
}

// usable refuses a stored document that management would refuse as well. It
// also returns the version of the document.
func usable(found postgres.Revisions, tools map[string]policy.Tool) (*policy.Compiled, string, error) {
	registry, label := rules.BuiltIn(), model.RevisionLabel(found.Stored.Revision)
	compiled, err := policy.Compile(found.Stored.Content, found.Stored.Digest, registry)
	if err != nil {
		return nil, "", fmt.Errorf("this release cannot use %s: %w", label, err)
	}
	doc, err := policy.Parse(found.Stored.Content)
	if err != nil {
		return nil, "", err
	}
	refs := policy.References{Agents: map[uuid.UUID]bool{}, Integrations: map[uuid.UUID]bool{}, Tools: tools}
	for id := range found.Agents {
		refs.Agents[id] = true
	}
	for id := range found.Integrations {
		refs.Integrations[id] = true
	}
	if bad := policy.Check(doc, registry, refs); len(bad) > 0 {
		return nil, "", fmt.Errorf("%s is not valid any more: %s at %s", label, bad[0].Code, bad[0].Path)
	}
	return compiled, doc.Schema, nil
}

// differences says what the stored policy decides in another way than the active
// one, with what becomes wider first.
func differences(found postgres.Revisions, next *policy.Compiled, tools map[string]policy.Tool) []string {
	current, err := policy.Compile(found.Active.Content, found.Active.Digest, rules.BuiltIn())
	if err != nil {
		return []string{fmt.Sprintf("this release cannot evaluate %s, so it cannot say what becomes wider", model.RevisionLabel(found.Active.Revision))}
	}
	bySlug := func(slugs map[uuid.UUID]string) []uuid.UUID {
		return slices.SortedFunc(maps.Keys(slugs), func(a, b uuid.UUID) int { return strings.Compare(slugs[a], slugs[b]) })
	}
	var wider, stricter []string
	for _, change := range policy.Compare(current, next, bySlug(found.Agents), bySlug(found.Integrations), tools) {
		names := make([]string, len(change.Agents))
		for i, id := range change.Agents {
			names[i] = found.Agents[id]
		}
		if more := len(names) - 5; more > 0 {
			names = append(names[:5], fmt.Sprintf("%d more", more))
		}
		line := fmt.Sprintf("%s %s: %s to %s for %s%s", found.Integrations[change.Integration], change.Tool, change.Before.Decision, change.After.Decision, strings.Join(names, ", "), inWords(change))
		switch {
		case change.Example == nil:
			wider = append(wider, "possibly wider, too many conditions to compare: "+line)
		case change.Widens():
			wider = append(wider, "wider: "+line)
		default:
			stricter = append(stricter, "stricter: "+line)
		}
	}
	if len(wider)+len(stricter) == 0 {
		return []string{"no decision"}
	}
	return append(wider, stricter...)
}

// inWords describes the requests that a change is about, or nothing if every
// request changes.
func inWords(change policy.Change) string {
	e := change.Example
	if e == nil {
		return ""
	}
	var parts []string
	for _, name := range e.Other {
		parts = append(parts, "with any other "+name)
	}
	for _, name := range slices.Sorted(maps.Keys(e.Arguments)) {
		v := e.Arguments[name]
		if text, ok := v.(string); ok {
			v = strconv.QuoteToASCII(text)
		}
		part := fmt.Sprintf("with %s %v", name, v)
		if n := e.Alike[name]; n > 0 {
			part += fmt.Sprintf(" and %d more like it", n)
		}
		parts = append(parts, part)
	}
	for _, name := range e.Absent {
		parts = append(parts, "without "+name)
	}
	for _, w := range []model.Window{model.WindowMinute, model.WindowHour} {
		switch n, matters := e.Calls[w]; {
		case !matters:
		case n == 0:
			parts = append(parts, fmt.Sprintf("until the limit for one %s is used up", w))
		default:
			parts = append(parts, fmt.Sprintf("from %d calls in one %s on", n, w))
		}
	}
	out := ""
	if len(parts) > 0 {
		out = ", for example " + strings.Join(parts, " and ")
	}
	if change.More {
		out += ", and for more requests"
	}
	return out
}

// identityDigest is keyed, because an exported ledger would otherwise let
// anyone test a guessed address or name. It is empty for a person who cannot
// sign in.
func identityDigest(key []byte, issuer, subject string) string {
	if subject == "" {
		return ""
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("aegis.identity.v1\x00" + issuer + "\x00" + subject))
	return hex.EncodeToString(mac.Sum(nil))
}

// owner opens the owner role together with the signing key.
func (c *Config) owner(ctx context.Context) (postgres.OwnerStore, *evidence.Writer, func(), error) {
	signer, err := c.signer()
	if err != nil {
		return postgres.OwnerStore{}, nil, nil, err
	}
	db, err := c.open(ctx, roleOwner, fileOwnerPassword, 1, maintenanceTimeout)
	if err != nil {
		return postgres.OwnerStore{}, nil, nil, err
	}
	return postgres.OwnerStore{DB: db}, evidence.NewWriter(c.TenantID, signer), db.Close, nil
}

// runUnfreeze ends a freeze. It works only after a newer confirmed checkpoint,
// so the decision rests on the verifier and not on the operator's word.
func runUnfreeze(ctx context.Context, args []string) error {
	c, err := configFlag("admin unfreeze", args)
	if err != nil {
		return err
	}
	if err := unfreeze(ctx, c); err != nil {
		return err
	}
	fmt.Println("dispatch is open again")
	return nil
}

func unfreeze(ctx context.Context, c Config) error {
	store, writer, closeDB, err := c.owner(ctx)
	if err != nil {
		return err
	}
	defer closeDB()
	ctx, cancel := context.WithTimeout(ctx, maintenanceTimeout)
	defer cancel()
	return store.Unfreeze(ctx, writer.Append)
}
