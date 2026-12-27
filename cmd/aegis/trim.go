package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"hash"
	"io"
	"iter"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/postgres"
)

// minKeepDays leaves a month in which a mistake is still easy to explain. Only a
// test changes it, because nothing can sign an event of the past.
var minKeepDays = 30

// trimTimeout is far above the minute that the largest removal took here, half
// of it for the signatures of the archive. Agents do not wait for it.
const trimTimeout = 15 * time.Minute

// retentionVersion is the first schema version that knows a ledger without its
// oldest events.
const retentionVersion = 9

// trim is one step of the way that removes old events.
type trim struct {
	age time.Duration
	// archive is empty to look what may go.
	archive string
	// confirm repeats the last event of the archive.
	confirm int64
}

func runTrim(ctx context.Context, args []string) error {
	var in trim
	var config string
	var keepDays int
	if err := flags("admin trim", args, func(fs *flag.FlagSet) {
		fs.StringVar(&config, "config", "/etc/aegis/aegis.json", "configuration file")
		fs.IntVar(&keepDays, "keep-days", 90, "keep at least the events of this many days")
		fs.StringVar(&in.archive, "archive", "", "export of exactly the events that go")
		fs.Int64Var(&in.confirm, "confirm", 0, "remove them, repeat the last event of the archive")
	}); err != nil {
		return err
	}
	if keepDays < minKeepDays {
		return &exitError{2, fmt.Errorf("--keep-days must be at least %d", minKeepDays)}
	}
	in.age = time.Duration(keepDays) * 24 * time.Hour
	c, err := loadConfig(config)
	if err != nil {
		return err
	}
	lines, err := trimLedger(ctx, c, in)
	for _, line := range lines {
		fmt.Println(line)
	}
	return err
}

// trimLedger removes nothing before the archive was checked with the public keys
// and compared with the ledger.
func trimLedger(ctx context.Context, c Config, in trim) ([]string, error) {
	if in.confirm != 0 && in.archive == "" {
		return nil, &exitError{2, errors.New("--confirm needs --archive")}
	}
	keys, err := c.auditKeys()
	if err != nil {
		return nil, err
	}
	store, writer, closeDB, err := c.owner(ctx)
	if err != nil {
		return nil, err
	}
	defer closeDB()
	ctx, cancel := context.WithTimeout(ctx, trimTimeout)
	defer cancel()
	may, err := store.Removable(ctx, in.age, c.CheckpointsRequired)
	// Whoever repeats a removal must learn whether it happened, also while
	// dispatch is frozen.
	repeated := in.confirm != 0 && in.confirm == may.Start
	if err != nil && !repeated {
		return nil, err
	}
	if in.archive == "" {
		if may.Through == may.Start {
			return []string{"no event may be removed now, because " + may.Why}, nil
		}
		return []string{
			fmt.Sprintf("events %d through %d may be removed, no more because %s", may.Start+1, may.Through, may.Why),
			fmt.Sprintf("archive them first: aegis export --after %d --through %d --out <archive>", may.Start, may.Through),
		}, nil
	}
	f, err := os.Open(in.archive)
	if err != nil {
		return nil, errors.New("the archive is not readable")
	}
	defer func() { _ = f.Close() }()
	digest, events := sha256.New(), &body{Hash: sha256.New()}
	start, startTag := may.Start, may.StartTag
	if repeated {
		// Perhaps the answer of the first attempt was lost.
		start, startTag = may.Before, may.BeforeTag
	}
	last, used, err := evidence.Sealed(io.TeeReader(f, io.MultiWriter(digest, events)), keys, c.TenantID, start, startTag)
	if err != nil {
		return nil, err
	}
	through, tag, err := position(last)
	if err != nil {
		return nil, err
	}
	if in.confirm != 0 && in.confirm != through {
		return nil, fmt.Errorf("the archive ends with event %d and not with %d, so nothing was changed", through, in.confirm)
	}
	same := func(stored iter.Seq[ports.LedgerRecord]) bool {
		found := sha256.New()
		for r := range stored {
			if evidence.WriteLine(found, r) != nil {
				return false
			}
		}
		return bytes.Equal(found.Sum(nil), events.Sum(nil))
	}
	sum := hex.EncodeToString(digest.Sum(nil))
	removed, err := store.Trim(ctx, postgres.Trim{Through: through, Tag: tag, Same: same, KeyIDs: used, Digest: sum, Age: in.age, Confirmed: c.CheckpointsRequired,
		Version: retentionVersion, Commit: in.confirm == through}, writer.Append)
	switch {
	case errors.Is(err, ports.ErrCommitUncertain):
		return nil, fmt.Errorf("nobody knows whether the events were removed, so keep the archive and run the same command again: %w", err)
	case err != nil:
		return nil, err
	case removed == 0:
		return []string{fmt.Sprintf("the events through %d were removed already, nothing was changed", through)}, nil
	case in.confirm == 0:
		return []string{
			fmt.Sprintf("the archive is complete and holds events %d through %d, its SHA-256 is %s", start+1, through, sum),
			fmt.Sprintf("nothing was changed, store a second copy of it elsewhere and repeat the command with --confirm %d", through),
		}, nil
	}
	return []string{
		fmt.Sprintf("%d events through %d were removed, the ledger now starts with event %d", removed, through, through+1),
		"keep the archive and the public keys: only they can still prove these events",
	}, nil
}

// body digests an archive without its first line, which describes the range.
type body struct {
	hash.Hash
	begun bool
}

func (b *body) Write(p []byte) (int, error) {
	rest := p
	if !b.begun {
		_, rest, b.begun = bytes.Cut(p, []byte("\n"))
	}
	_, _ = b.Hash.Write(rest)
	return len(p), nil
}

// exported stores an export so that it survives a crash of this computer.
func exported(path string, write func(io.Writer) error) error {
	// Never overwrite evidence.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := cmp.Or(write(f), errors.Join(f.Sync(), f.Close())); err != nil || runtime.GOOS == "windows" {
		return err // Windows cannot sync a directory.
	}
	// The name of the file must survive too.
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
