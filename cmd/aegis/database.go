package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/connectors"
	"github.com/Bol-F/Aegis/internal/connectors/tickets"
	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/manage"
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
	if created {
		fmt.Println("created the lab configuration")
	} else {
		fmt.Println("the lab configuration already matches, nothing changed")
	}
	return nil
}

// Names of the synthetic lab records.
const (
	labIntegration = "lab-tickets"
	labAgent       = "triage-bot"
	labTarget      = "lab-ticket-service"
)

func seed(ctx context.Context, c Config) (bool, error) {
	signer, err := c.signer()
	if err != nil {
		return false, err
	}
	binding, err := c.key(fileBindingKey)
	if err != nil {
		return false, err
	}
	agent, err := c.token(fileAgentToken, identity.AgentPrefix)
	if err != nil {
		return false, err
	}
	reader, err := c.token(fileReaderToken, identity.ReaderPrefix)
	if err != nil {
		return false, err
	}
	catalog, err := c.catalog()
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, maintenanceTimeout)
	defer cancel()
	db, err := c.open(ctx, roleOwner, fileOwnerPassword, 1, maintenanceTimeout)
	if err != nil {
		return false, err
	}
	defer db.Close()
	// A lab may run for weeks. In a pilot no agent key lives longer than one
	// that an operator could issue.
	var lifetime time.Duration
	if c.Mode == modePilot {
		lifetime = manage.MaxAgentToken
	}
	return postgres.OwnerStore{DB: db}.Seed(ctx, postgres.Seed{
		TenantSlug: c.TenantSlug, BindingKeyID: evidence.KeyID(binding), AuditKeyID: signer.KeyID(),
		Reader:      postgres.SeedPerson{Slug: "demo-analyst", DisplayName: "Demo analyst", Role: "analyst"},
		ReaderToken: postgres.SeedToken{KeyID: reader.KeyID, Digest: reader.Digest},
		Owner:       postgres.SeedPerson{Slug: "triage-owner", DisplayName: "Triage owner", Role: "developer"},
		AgentSlug:   labAgent, AgentToken: postgres.SeedToken{KeyID: agent.KeyID, Digest: agent.Digest}, AgentTokenLifetime: lifetime,
		Integration: labIntegration, Connector: connectors.DisabledKind, TargetRef: labTarget, TargetLabel: "Lab ticket service",
		CatalogDigest: catalog.Digest(connectors.DisabledKind),
		Policy:        labPolicy,
	}, evidence.NewWriter(c.TenantID, signer).Append)
}

// labPolicy is revision 1: one deny rule and no grant.
func labPolicy(agent, integration uuid.UUID) (content []byte, digest, id, schema string, count int, err error) {
	doc := policy.Document{Schema: policy.Schema, ID: "lab-policy", Rules: []rules.Rule{{
		ID: "block-close", Kind: "exact", AgentID: agent, IntegrationID: integration, Tool: tickets.CloseTool,
		Effect: string(model.Deny), Reason: "close_forbidden",
	}}}
	content, digest, err = policy.Encode(doc)
	return content, digest, doc.ID, doc.Schema, len(doc.Rules), err
}

var errNotReady = errors.New("not ready")
