package main

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"uuid"

	"github.com/Bol-F/Aegis/internal/connectors"
	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/policy"
	"github.com/Bol-F/Aegis/internal/policy/rules"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/postgres"
	"github.com/Bol-F/Aegis/internal/review"
)

// recovery names the position that the verifier confirmed last.
type recovery struct {
	head    string // the file with it
	without bool   // that file is lost too
	confirm int64  // the end of the copy that the operator saw
}

func runRecover(ctx context.Context, args []string) error {
	var in recovery
	var config string
	if err := flags("admin recover", args, func(fs *flag.FlagSet) {
		fs.StringVar(&config, "config", "/etc/aegis/aegis.json", "configuration file")
		fs.StringVar(&in.head, "head", "", "copy of the saved position of the verifier")
		fs.BoolVar(&in.without, "without-head", false, "the saved position is lost too")
		fs.Int64Var(&in.confirm, "confirm", 0, "last event of the restored copy; without it nothing changes and the effect is shown")
	}); err != nil {
		return err
	}
	c, err := loadConfig(config)
	if err != nil {
		return err
	}
	lines, err := recoverCopy(ctx, c, in)
	for _, line := range lines {
		fmt.Println(line)
	}
	return err
}

// recoverCopy is the only way back to open dispatch after a restore. It ends
// all authority in the copy, whatever the copy says about it.
func recoverCopy(ctx context.Context, c Config, in recovery) (lines []string, err error) {
	switch {
	case (in.head == "") != in.without:
		return nil, errors.New("recover needs either --head or --without-head")
	case in.confirm < 0:
		return nil, errors.New("--confirm needs the number of the last event")
	case !c.CheckpointsRequired:
		return nil, errors.New("recover needs the independent verifier, so checkpoints_required must be on")
	}
	var saved *evidence.SavedHead
	if !in.without {
		if saved, err = loadHead(in.head); err != nil {
			return nil, err
		}
	}
	end, kept, err := c.intact(ctx, saved)
	if err != nil {
		return nil, err
	}
	catalog, err := c.catalog()
	if err != nil {
		return nil, err
	}
	store, writer, closeDB, err := c.owner(ctx)
	if err != nil {
		return nil, err
	}
	defer closeDB()
	if end.KeyID != writer.KeyID() {
		return nil, fmt.Errorf("the copy continues under audit key %s, and the signing key is %s: use the key files from the time of the backup, repeat each rotation to the same new key and then run recover", end.KeyID, writer.KeyID())
	}
	change := postgres.Recovery{Cause: string(review.Restored), Connector: connectors.DisabledKind, Policy: noRules, Commit: in.confirm != 0}
	if change.EndSeq, change.EndTag, err = position(*end); err != nil {
		return nil, err
	}
	if change.Commit && in.confirm != change.EndSeq {
		return nil, fmt.Errorf("the copy ends at event %d and not %d, so nothing was changed", change.EndSeq, in.confirm)
	}
	if saved != nil {
		if change.ConfirmedSeq, change.ConfirmedTag, err = position(*saved); err != nil {
			return nil, err
		}
	}
	if catalog.Offers(change.Connector) != nil {
		return nil, errors.New("the connector for a switched off integration offers a tool")
	}
	ctx, cancel := context.WithTimeout(ctx, maintenanceTimeout)
	defer cancel()
	done, err := store.Recover(ctx, change, writer.Append)
	if errors.Is(err, ports.ErrCommitUncertain) {
		return nil, fmt.Errorf("nobody knows whether this was stored, so look at the result and repeat it: %w", err)
	}
	if err != nil {
		return nil, err
	}
	return describeRecovery(change, done, saved != nil, kept), nil
}

func describeRecovery(in postgres.Recovery, done postgres.Recovered, saved, kept bool) []string {
	lines := []string{fmt.Sprintf("the chain of the restored copy is intact and ends at event %d of %s", in.EndSeq, done.EndAt)}
	switch {
	case !saved:
		lines = append(lines, "without the saved position nobody can tell how many events are lost")
	case kept:
		lines = append(lines, fmt.Sprintf("the copy holds event %d, which the verifier confirmed last, but later events may be lost", in.ConfirmedSeq))
	default:
		lines = append(lines, fmt.Sprintf("event %d, which the verifier confirmed last, is lost", in.ConfirmedSeq))
	}
	policy := "the active policy has no rule already"
	if done.Policy != 0 {
		policy = "a policy without rules becomes active"
	}
	effect := fmt.Sprintf("%d agents and %d people are disabled, %d OAuth clients and %d sessions are revoked, %d open reviews end, %d integrations are switched off, %s and dispatch is closed",
		done.Agents, done.People, done.Clients, done.Sessions, done.Reviews, done.Integrations, policy)
	if !in.Commit {
		return append(lines, "this would happen: "+effect, fmt.Sprintf("nothing was changed, repeat the command with --confirm %d", in.EndSeq))
	}
	next := "on the machine of the verifier run the check once with --accept-recovery " + done.Tag[:32]
	if !saved {
		next = "on the machine of the verifier run the check once with --first"
	}
	return append(lines, "done: "+effect,
		"admin apply brings back exactly what its file says, so remove everyone who has left since the backup",
		next+", then run aegis admin unfreeze here")
}

func position(h evidence.SavedHead) (int64, []byte, error) {
	seq, errSeq := strconv.ParseInt(h.Seq, 10, 64)
	tag, errTag := hex.DecodeString(h.Tag)
	if errSeq != nil || errTag != nil || seq < 1 || len(tag) != evidence.TagSize {
		return 0, nil, errors.New("the saved position is not valid")
	}
	return seq, tag, nil
}

// intact checks the whole chain of the copy before anything is signed on top
// of it. It returns the end of the ledger and whether the saved position is
// part of it.
func (c *Config) intact(ctx context.Context, saved *evidence.SavedHead) (end *evidence.SavedHead, kept bool, err error) {
	keys, err := c.auditKeys()
	if err != nil {
		return nil, false, err
	}
	in, out := io.Pipe()
	defer func() { _ = in.Close() }()
	var failed error
	exported := make(chan struct{})
	go func() {
		defer close(exported)
		failed = export(ctx, *c, 0, 0, out)
		_ = out.CloseWithError(failed)
	}()
	walk := evidence.WalkRestored(keys.Trusted, saved).Under(keys)
	report := walk.Next(in)
	if report.Status != evidence.Mismatch && report.Last != nil && !walk.Whole() {
		report = walk.Unexplained()
	}
	_ = in.Close() // Ends the export after a mismatch.
	<-exported
	switch {
	case failed != nil && !errors.Is(failed, io.ErrClosedPipe):
		return nil, false, failed
	case report.Status == evidence.Mismatch:
		return nil, false, fmt.Errorf("the copy is not intact at event %d: %s; check that the key files are from the time of this backup, otherwise use another one", report.BadSeq, report.Detail)
	case report.Last == nil:
		return nil, false, errors.New(report.Detail)
	}
	// The recovery itself is the next event. Under a wrong list it would look forged.
	if seq, _, err := position(*report.Last); err != nil {
		return nil, false, err
	} else if report.Last.KeyID == keys.At(math.MaxInt64) && keys.At(seq+1) != report.Last.KeyID {
		return nil, false, fmt.Errorf("secret file %s says that a retired key signs event %d, but the copy gave the ledger to the next key before", fileRetiredKeys, seq+1)
	}
	return report.Last, report.Status == evidence.Verified, nil
}

// fileRetiredKeys holds the public audit keys that were replaced. Each line is
// a key and the last event that it signed, as aegis admin rotate prints it.
// Without it, events from before a rotation cannot be checked here.
const fileRetiredKeys = "audit_retired.pub"

// auditKeys are the public keys that this installation signed with.
func (c *Config) auditKeys() (evidence.Keyring, error) {
	var none evidence.Keyring
	signer, err := c.signer()
	if err != nil {
		return none, err
	}
	var retired []evidence.Retired
	data, err := os.ReadFile(filepath.Join(c.SecretsDir, fileRetiredKeys))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return none, fmt.Errorf("secret file %s is not readable", fileRetiredKeys)
	}
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		var r evidence.Retired
		ok := len(fields) == 2
		if ok {
			r.Key, ok = parseKey(fields[0])
		}
		if ok {
			r.Through, err = strconv.ParseInt(fields[1], 10, 64)
			ok = err == nil
		}
		if !ok {
			return none, fmt.Errorf("each line of secret file %s must be a public key and the number of its last event", fileRetiredKeys)
		}
		retired = append(retired, r)
	}
	keys, err := evidence.NewKeyring(signer.Public(), retired...)
	if err != nil {
		return none, fmt.Errorf("secret file %s: %w", fileRetiredKeys, err)
	}
	return keys, nil
}

// noRules is a policy that denies everything.
func noRules(id string) (content []byte, digest, schema string, err error) {
	content, digest, err = policy.Encode(policy.Document{Schema: policy.Schema, ID: id, Rules: []rules.Rule{}})
	return content, digest, policy.Schema, err
}

// emptyPolicy is revision 1 of a real installation. Every release can evaluate
// policy/v1.
func emptyPolicy(uuid.UUID, uuid.UUID) (content []byte, digest, id, schema string, count int, err error) {
	id = "agent-access"
	content, digest, schema, err = noRules(id)
	return content, digest, id, schema, 0, err
}
