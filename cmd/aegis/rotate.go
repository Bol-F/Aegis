package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/postgres"
	"github.com/Bol-F/Aegis/internal/review"
)

func runRotate(ctx context.Context, args []string) error {
	var config, signing, binding string
	if err := flags("admin rotate", args, func(fs *flag.FlagSet) {
		fs.StringVar(&config, "config", "/etc/aegis/aegis.json", "configuration file")
		fs.StringVar(&signing, "signing-key", "", "file with the new audit signing key")
		fs.StringVar(&binding, "binding-key", "", "file with the new action binding key")
	}); err != nil {
		return err
	}
	if (signing == "") == (binding == "") {
		return &exitError{2, errors.New("rotate needs either --signing-key or --binding-key")}
	}
	c, err := loadConfig(config)
	if err != nil {
		return err
	}
	rotate, path := rotateSigningKey, signing
	if binding != "" {
		rotate, path = rotateBindingKey, binding
	}
	lines, err := rotate(ctx, c, path)
	for _, line := range lines {
		fmt.Println(line)
	}
	return err
}

// rotateSigningKey hands the ledger over to a new key. The configured key signs
// that, so this must run before the files are exchanged. It changes no file.
func rotateSigningKey(ctx context.Context, c Config, path string) ([]string, error) {
	seed, err := readKey(path, fileSigningKey)
	if err != nil {
		return nil, err
	}
	next, err := evidence.NewSigner(seed)
	if err != nil {
		return nil, err
	}
	// Any 32 bytes are a key, also a published one. The pair proves the right file.
	if public, err := readKey(filepath.Join(filepath.Dir(path), fileVerifyKey), fileVerifyKey); err != nil || !bytes.Equal(public, next.Public()) {
		return nil, fmt.Errorf("the new signing key needs its own %s beside it", fileVerifyKey)
	}
	old, err := c.signer()
	if err != nil {
		return nil, err
	}
	ring, err := evidence.NewKeyring(old.Public())
	if err != nil {
		return nil, err
	}
	genuine := func(r ports.LedgerRecord, seq int64) bool { return evidence.HandedOver(r, seq, ring, next.KeyID()) }
	var after []string
	return c.rotate(ctx, "audit key", next.KeyID(), &after, func(store postgres.OwnerStore, writer *evidence.Writer) (bool, error) {
		changed, through, err := store.RotateAuditKey(ctx, postgres.Rotation{Old: writer.KeyID(), New: next.KeyID()}, writer.Append, genuine)
		if err == nil && writer.KeyID() != next.KeyID() {
			// Also after a repeat: the first answer may be lost.
			after = []string{
				fmt.Sprintf("add this line to %s, it stays there forever: %s %d", fileRetiredKeys, hex.EncodeToString(old.Public()), through),
				fmt.Sprintf("put the new files in the place of %s and %s before you start a gateway", fileSigningKey, fileVerifyKey),
				"the verifier needs both public keys, and an older backup needs the old signing key",
			}
		}
		return changed, err
	})
}

func rotateBindingKey(ctx context.Context, c Config, path string) ([]string, error) {
	next, err := readKey(path, fileBindingKey)
	if err != nil {
		return nil, err
	}
	old, err := c.key(fileBindingKey)
	if err != nil {
		return nil, err
	}
	var after []string
	return c.rotate(ctx, "action binding key", evidence.KeyID(next), &after, func(store postgres.OwnerStore, writer *evidence.Writer) (bool, error) {
		changed, reviews, err := store.RotateBindingKey(ctx, postgres.Rotation{Old: evidence.KeyID(old), New: evidence.KeyID(next), Cause: string(review.BindingChanged)}, writer.Append)
		if changed {
			after = []string{fmt.Sprintf("%d open reviews ended", reviews)}
		}
		if evidence.KeyID(old) != evidence.KeyID(next) {
			after = append(after, fmt.Sprintf("put the new file in the place of %s before you start a gateway", fileBindingKey),
				"a repeated request from before the change is refused as idempotency_mismatch, and an older backup needs the old key")
		}
		return changed, err
	})
}

func (c *Config) rotate(ctx context.Context, name, next string, after *[]string, change func(postgres.OwnerStore, *evidence.Writer) (bool, error)) ([]string, error) {
	store, writer, closeDB, err := c.owner(ctx)
	if err != nil {
		return nil, err
	}
	defer closeDB()
	first := fmt.Sprintf("the %s is now %s", name, next)
	switch changed, err := change(store, writer); {
	case errors.Is(err, ports.ErrCommitUncertain):
		return nil, fmt.Errorf("nobody knows whether the %s was replaced, so run the same command again before you exchange a file: %w", name, err)
	case err != nil:
		return nil, err
	case !changed:
		first = fmt.Sprintf("the %s is %s already, nothing was changed", name, next)
	}
	return append([]string{first}, *after...), nil
}

// readKey reads a new 32-byte key from a file outside the secrets directory. The
// name must fit, because a password and every other key look the same.
func readKey(path, name string) ([]byte, error) {
	if filepath.Base(path) != name {
		return nil, fmt.Errorf("the new key must be in a file named %s", name)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("the new key file is not readable")
	}
	key, ok := parseKey(strings.TrimSpace(string(data)))
	if !ok {
		return nil, errors.New("the new key file does not hold a 32-byte key")
	}
	return key, nil
}
