package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/connectors"
	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/policy"
	"github.com/Bol-F/Aegis/internal/policy/rules"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/postgres"
	"github.com/Bol-F/Aegis/migrations"
)

const maintenanceTimeout = 60 * time.Second

func runMigrate(ctx context.Context, args []string) error {
	c, err := configFlag("migrate", args)
	if err != nil {
		return err
	}
	applied, err := migrate(ctx, c)
	if err != nil {
		return err
	}
	fmt.Printf("applied %d migrations\n", len(applied))
	return nil
}

func migrate(ctx context.Context, c Config) ([]postgres.Migration, error) {
	all, err := postgres.LoadMigrations(migrations.Files)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, maintenanceTimeout)
	defer cancel()
	db, err := c.open(ctx, roleOwner, fileOwnerPassword, 1, maintenanceTimeout)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	// The first migration runs before a ledger exists and needs no key.
	var record func(context.Context, ports.LedgerTx, postgres.Migration) error
	if _, err := os.Stat(filepath.Join(c.SecretsDir, fileSigningKey)); err == nil {
		signer, err := c.signer()
		if err != nil {
			return nil, err
		}
		writer := evidence.NewWriter(c.TenantID, signer)
		record = func(ctx context.Context, tx ports.LedgerTx, m postgres.Migration) error {
			return writer.Append(ctx, tx, model.Event{ActorType: model.ActorOffline, Kind: model.KindMigrated,
				SafeSummary: map[string]any{"schema_version": m.Version, "checksum": m.Checksum}})
		}
	}
	return db.Migrate(ctx, all, record)
}

func runSeed(ctx context.Context, args []string) error {
	c, err := configFlag("seed", args)
	if err != nil {
		return err
	}
	created, err := seed(ctx, c)
	if err != nil {
		return err
	}
	switch {
	case created && c.Mode == modePilot:
		fmt.Println("created the tenant with an empty policy, add the first people with aegis admin apply")
	case created:
		fmt.Println("created the lab configuration")
	case c.Mode == modePilot:
		fmt.Println("the installation exists and matches, nothing changed")
		return reportLab(ctx, c)
	default:
		fmt.Println("the lab configuration already matches, nothing changed")
	}
	return nil
}

// reportLab tells the operator of a pilot which records of the lab still work.
// They are part of a signed history, so nothing here removes them.
func reportLab(ctx context.Context, c Config) error {
	ctx, cancel := context.WithTimeout(ctx, maintenanceTimeout)
	defer cancel()
	db, err := c.open(ctx, roleOwner, fileOwnerPassword, 1, maintenanceTimeout)
	if err != nil {
		return err
	}
	defer db.Close()
	found, err := postgres.OwnerStore{DB: db}.LabRecords(ctx, []string{labReader, labOwner}, labAgent)
	if err != nil || len(found) == 0 {
		return err
	}
	fmt.Printf("an earlier release put lab records into this installation, and these still work: %s\n", strings.Join(found, ", "))
	fmt.Println("disable the agent in the console and the people with aegis admin apply")
	return nil
}

// Names of the synthetic lab records.
const (
	labReader      = "demo-analyst"
	labOwner       = "triage-owner"
	labIntegration = "lab-tickets"
	labAgent       = "triage-bot"
	labTarget      = "lab-ticket-service"
)

// seed creates what serve needs. A pilot gets its tenant, the key IDs, the
// ledger head and a policy without rules. Only the lab also gets people, an
// agent and an integration, so none of them can enter a customer's ledger.
func seed(ctx context.Context, c Config) (bool, error) {
	signer, err := c.signer()
	if err != nil {
		return false, err
	}
	binding, err := c.key(fileBindingKey)
	if err != nil {
		return false, err
	}
	first := postgres.Seed{TenantSlug: c.TenantSlug, BindingKeyID: evidence.KeyID(binding), AuditKeyID: signer.KeyID(), Policy: emptyPolicy}
	if c.Mode == modeDemo {
		if first.Lab, err = c.lab(); err != nil {
			return false, err
		}
		first.Policy = labPolicy
	}
	ctx, cancel := context.WithTimeout(ctx, maintenanceTimeout)
	defer cancel()
	db, err := c.open(ctx, roleOwner, fileOwnerPassword, 1, maintenanceTimeout)
	if err != nil {
		return false, err
	}
	defer db.Close()
	return postgres.OwnerStore{DB: db}.Seed(ctx, first, evidence.NewWriter(c.TenantID, signer).Append)
}

// lab returns the synthetic records of the demonstration.
func (c *Config) lab() (*postgres.SeedLab, error) {
	agent, err := c.token(fileAgentToken, identity.AgentPrefix)
	if err != nil {
		return nil, err
	}
	reader, err := c.token(fileReaderToken, identity.ReaderPrefix)
	if err != nil {
		return nil, err
	}
	catalog, err := c.catalog()
	if err != nil {
		return nil, err
	}
	return &postgres.SeedLab{
		Reader:      postgres.SeedPerson{Slug: labReader, DisplayName: "Demo analyst", Role: "analyst"},
		ReaderToken: postgres.SeedToken{KeyID: reader.KeyID, Digest: reader.Digest},
		Owner:       postgres.SeedPerson{Slug: labOwner, DisplayName: "Triage owner", Role: "developer"},
		AgentSlug:   labAgent, AgentToken: postgres.SeedToken{KeyID: agent.KeyID, Digest: agent.Digest},
		Integration: labIntegration, Connector: connectors.DisabledKind, TargetRef: labTarget, TargetLabel: "Lab ticket service",
		CatalogDigest: catalog.Digest(connectors.DisabledKind),
	}, nil
}

// emptyPolicy is revision 1 of a real installation. It has no rule, so it
// denies everything. Every release can evaluate policy/v1.
func emptyPolicy(uuid.UUID, uuid.UUID) (content []byte, digest, id, schema string, count int, err error) {
	doc := policy.Document{Schema: policy.Schema, ID: "agent-access", Rules: []rules.Rule{}}
	content, digest, err = policy.Encode(doc)
	return content, digest, doc.ID, doc.Schema, 0, err
}

// labPolicy is revision 1: one deny rule and no grant.
func labPolicy(agent, integration uuid.UUID) (content []byte, digest, id, schema string, count int, err error) {
	doc := policy.Document{Schema: policy.Schema, ID: "lab-policy", Rules: []rules.Rule{{
		ID: "block-close", Kind: "exact", AgentID: agent, IntegrationID: integration, Tool: "incident.close",
		Effect: string(model.Deny), Reason: "close_forbidden",
	}}}
	content, digest, err = policy.Encode(doc)
	return content, digest, doc.ID, doc.Schema, len(doc.Rules), err
}

var errNotReady = errors.New("not ready")
