package main

import (
	"bufio"
	"context"
	"encoding/hex"
	json "encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/postgres"
)

func runExport(ctx context.Context, args []string) error {
	var path, out string
	var after int64
	if err := flags("export", args, func(fs *flag.FlagSet) {
		fs.StringVar(&path, "config", "/etc/aegis/aegis.json", "configuration file")
		fs.StringVar(&out, "out", "", "output file, standard output if empty")
		fs.Int64Var(&after, "after", 0, "export only events after this sequence")
	}); err != nil {
		return err
	}
	c, err := loadConfig(path)
	if err != nil {
		return err
	}
	if after < 0 {
		return errors.New("--after must not be negative")
	}
	var w io.Writer = os.Stdout
	if out != "" {
		// Never overwrite evidence.
		f, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		w = f
	}
	return export(ctx, c, after, w)
}

func export(ctx context.Context, c Config, after int64, w io.Writer) error {
	db, err := c.open(ctx, roleExport, fileExportPassword, 1, maintenanceTimeout)
	if err != nil {
		return err
	}
	defer db.Close()
	buffered := bufio.NewWriter(w)
	err = postgres.ExportStore{DB: db}.Range(ctx, after,
		func(r ports.LedgerRecord) error { return evidence.WriteLine(buffered, r) },
		func(head model.Head, previous []byte) error {
			if after > head.Seq {
				return errors.New("the ledger ends before that sequence")
			}
			line, err := json.Marshal(evidence.ManifestFor(c.TenantID, after+1, head.Seq, previous, head.Now))
			if err != nil {
				return err
			}
			_, err = buffered.Write(append(line, '\n'))
			return err
		})
	if err != nil {
		return fmt.Errorf("export: %w", err)
	}
	return buffered.Flush()
}

// stringList is a repeatable flag.
type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, ",") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }

// runVerify needs only an export, a saved head and public keys. It opens no
// database and no private key.
func runVerify(args []string) error {
	var in, headPath, save string
	var keys stringList
	if err := flags("verify", args, func(fs *flag.FlagSet) {
		fs.StringVar(&in, "in", "", "export file")
		fs.StringVar(&headPath, "head", "", "saved head file")
		fs.StringVar(&save, "save-head", "", "write the last valid position to this file")
		fs.Var(&keys, "key", "audit public key file, repeatable")
	}); err != nil {
		return err
	}
	if save != "" {
		// An existing head is evidence. Check against it instead of replacing it.
		if existing, err := os.Stat(save); !errors.Is(err, os.ErrNotExist) {
			if headPath == "" {
				headPath = save
			}
			if used, usedErr := os.Stat(headPath); err != nil || usedErr != nil || !os.SameFile(existing, used) {
				return errors.New("--save-head names an existing head that this run would not check, use the same file for --head")
			}
		}
	}
	report, err := verify(in, headPath, keys)
	if err != nil {
		return &exitError{evidence.Incomplete.ExitCode(), err}
	}
	line, err := json.Marshal(report)
	if err != nil {
		return err
	}
	fmt.Println(string(line))
	// The first head has nothing to compare with. Writing it is an explicit
	// operator action and never turns an incomplete result into a pass.
	if save != "" && report.Last != nil && (report.Status == evidence.Verified || headPath == "") {
		if err := saveHead(save, *report.Last); err != nil {
			return err
		}
	}
	if report.Status != evidence.Verified {
		return &exitError{report.Status.ExitCode(), errors.New(string(report.Status))}
	}
	return nil
}

func verify(in, headPath string, keys []string) (evidence.Report, error) {
	trusted, err := loadPublicKeys(keys)
	if err != nil {
		return evidence.Report{}, err
	}
	var head *evidence.SavedHead
	if headPath != "" {
		if head, err = loadHead(headPath); err != nil {
			return evidence.Report{}, err
		}
	}
	f, err := os.Open(in)
	if err != nil {
		return evidence.Report{}, errors.New("the export is not readable")
	}
	defer func() { _ = f.Close() }()
	return evidence.Verify(f, trusted, head), nil
}

func loadPublicKeys(paths []string) (evidence.Trusted, error) {
	var keys [][]byte
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, errors.New("a public key is not readable")
		}
		key, err := hex.DecodeString(strings.TrimSpace(string(data)))
		if err != nil {
			return nil, errors.New("a public key file is not valid")
		}
		keys = append(keys, key)
	}
	return evidence.NewTrusted(keys...)
}

func loadHead(path string) (*evidence.SavedHead, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("the saved head is not readable")
	}
	var head evidence.SavedHead
	if err := json.Unmarshal(data, &head, json.RejectUnknownMembers(true)); err != nil {
		return nil, errors.New("the saved head is not valid")
	}
	return &head, nil
}

// saveHead replaces the file atomically and never moves backward.
func saveHead(path string, head evidence.SavedHead) error {
	if old, err := loadHead(path); err == nil {
		from, errFrom := strconv.ParseInt(old.Seq, 10, 64)
		to, errTo := strconv.ParseInt(head.Seq, 10, 64)
		if errFrom != nil || errTo != nil || to < from || old.TenantID != head.TenantID {
			return errors.New("refusing to move the saved head backward or to another tenant")
		}
		if to == from && old.Tag != head.Tag {
			return errors.New("refusing to replace the saved head with another event of the same sequence")
		}
	} else if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
		return errors.New("the existing saved head is not valid, move it away first")
	}
	return writeHead(path, head)
}

func writeHead(path string, head evidence.SavedHead) error {
	head.SavedAt = time.Now().UTC().Format(model.TimeFormat)
	data, err := json.Marshal(head)
	if err != nil {
		return err
	}
	return replaceFile(path, append(data, '\n'))
}

func replaceFile(path string, data []byte) error {
	temporary := path + ".new"
	f, err := os.OpenFile(temporary, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	// Without the sync a power failure could leave an empty file behind the name.
	_, err = f.Write(data)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}
