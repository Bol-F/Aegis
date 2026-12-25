package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/postgres"
)

// repair names one damaged event and where its original is.
type repair struct {
	seq        int64
	from, keep string
}

func runRepair(ctx context.Context, args []string) error {
	var in repair
	var config string
	if err := flags("admin repair", args, func(fs *flag.FlagSet) {
		fs.StringVar(&config, "config", "/etc/aegis/aegis.json", "configuration file")
		fs.Int64Var(&in.seq, "seq", 0, "number of the damaged event, which the verifier names as bad_seq")
		fs.StringVar(&in.from, "from", "", "earlier export that still holds the event")
		fs.StringVar(&in.keep, "keep", "", "new file for the damaged event")
	}); err != nil {
		return err
	}
	c, err := loadConfig(config)
	if err != nil {
		return err
	}
	line, err := repairEvent(ctx, c, in)
	if err != nil {
		return err
	}
	fmt.Println(line)
	return nil
}

func repairEvent(ctx context.Context, c Config, in repair) (string, error) {
	if in.seq < 1 || in.from == "" || in.keep == "" {
		return "", errors.New("repair needs --seq, --from and --keep")
	}
	trusted, err := c.auditKeys()
	if err != nil {
		return "", err
	}
	f, err := os.Open(in.from)
	if err != nil {
		return "", errors.New("the export is not readable")
	}
	defer func() { _ = f.Close() }()
	good, err := evidence.Find(f, trusted, c.TenantID, in.seq)
	if err != nil {
		return "", err
	}
	store, writer, closeDB, err := c.owner(ctx)
	if err != nil {
		return "", err
	}
	defer closeDB()
	ctx, cancel := context.WithTimeout(ctx, maintenanceTimeout)
	defer cancel()
	changed, err := store.Repair(ctx, postgres.Repair{Seq: in.seq, Good: good, Follows: evidence.Follows,
		Intact: func(r ports.LedgerRecord) bool { return evidence.Check(r, trusted) == evidence.Authentic },
		Keep: func(r ports.LedgerRecord) error {
			// Never overwrite evidence.
			out, err := os.OpenFile(in.keep, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return errors.New("the damaged event could not be saved, so nothing was changed: --keep must name a new file")
			}
			return errors.Join(evidence.WriteLine(out, r), out.Sync(), out.Close())
		}}, writer.Append)
	switch {
	case errors.Is(err, ports.ErrCommitUncertain):
		return "", fmt.Errorf("nobody knows whether this was stored, so run it again with another --keep: %w", err)
	case err != nil:
		return "", err
	case !changed:
		return fmt.Sprintf("event %d is intact, nothing was changed", in.seq), nil
	}
	return fmt.Sprintf("event %d is the original again, wait until the verifier has confirmed the whole ledger and run aegis admin unfreeze", in.seq), nil
}
