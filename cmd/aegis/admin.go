package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"regexp"
	"slices"

	"github.com/Bol-F/Aegis/internal/connectors"
	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/postgres"
	"github.com/Bol-F/Aegis/internal/strict"
)

const adminUsage = `usage: aegis admin apply --file <changes.json> [--config <aegis.json>]
       aegis admin unfreeze [--config <aegis.json>]

  apply     bring people, roles, integrations and OAuth clients to the state in the file
  unfreeze  reopen dispatch after the verifier has confirmed the ledger again

These changes need the database owner and the signing key, and apply also needs
the action binding key. Run them offline.`

func runAdmin(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return &exitError{2, errors.New(adminUsage)}
	}
	switch args[0] {
	case "apply":
		return runApply(ctx, args[1:])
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
