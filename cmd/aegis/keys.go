package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/identity"
)

// runInit creates every secret file or none. It never prints a value.
func runInit(args []string) error {
	var dir string
	var pilot bool
	if err := flags("init", args, func(fs *flag.FlagSet) {
		fs.StringVar(&dir, "out", "", "directory outside the checkout")
		fs.BoolVar(&pilot, "pilot", false, "leave out the two tokens of the lab")
	}); err != nil {
		return err
	}
	if dir == "" {
		return errors.New("init needs --out")
	}
	created, err := createSecrets(dir, pilot)
	if err != nil {
		return err
	}
	if created {
		fmt.Println("created the secret files")
	} else {
		fmt.Println("the secret files are complete, nothing changed")
	}
	return nil
}

func createSecrets(dir string, pilot bool) (bool, error) {
	seed := make([]byte, 32)
	_, _ = rand.Read(seed) // crypto/rand.Read never returns an error.
	signer, err := evidence.NewSigner(seed)
	if err != nil {
		return false, err
	}
	random := func() string {
		b := make([]byte, 32)
		_, _ = rand.Read(b)
		return hex.EncodeToString(b)
	}
	files := []struct{ name, value string }{
		{fileAdminPassword, random()}, {fileOwnerPassword, random()}, {fileEnforcePassword, random()},
		{fileManagePassword, random()}, {fileExportPassword, random()}, {fileBindingKey, random()},
		{fileSigningKey, hex.EncodeToString(seed)}, {fileVerifyKey, hex.EncodeToString(signer.Public())},
		{fileAgentToken, identity.NewToken(identity.AgentPrefix).Raw}, {fileReaderToken, identity.NewToken(identity.ReaderPrefix).Raw},
	}
	if pilot {
		files = files[:len(files)-2]
	}
	var missing []string
	for _, f := range files {
		if _, err := os.Stat(filepath.Join(dir, f.name)); errors.Is(err, os.ErrNotExist) {
			missing = append(missing, f.name)
		} else if err != nil {
			return false, fmt.Errorf("cannot inspect %s", f.name)
		}
	}
	if len(missing) == 0 {
		return false, nil
	}
	if len(missing) != len(files) {
		return false, fmt.Errorf("the secret set is partial, missing: %s", strings.Join(missing, ", "))
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	var written []string
	for _, f := range files {
		// The directory is private. The files are readable so that a container
		// with another user ID can read a mounted copy.
		file := filepath.Join(dir, f.name)
		out, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			written = append(written, file)
			_, err = out.WriteString(f.value + "\n")
			err = errors.Join(err, out.Sync(), out.Close())
		}
		if err != nil {
			for _, w := range written {
				_ = os.Remove(w) // Only files that this run created.
			}
			return false, fmt.Errorf("cannot write %s", f.name)
		}
	}
	return true, nil
}

// key reads a 32-byte key stored as hex.
func (c *Config) key(name string) ([]byte, error) {
	text, err := c.secret(name)
	if err != nil {
		return nil, err
	}
	key, ok := parseKey(text)
	if !ok {
		return nil, fmt.Errorf("secret file %s does not hold a 32-byte key", name)
	}
	return key, nil
}

func parseKey(text string) ([]byte, bool) {
	key, err := hex.DecodeString(text)
	return key, err == nil && len(key) == 32
}

func (c *Config) signer() (*evidence.Signer, error) {
	seed, err := c.key(fileSigningKey)
	if err != nil {
		return nil, err
	}
	return evidence.NewSigner(seed)
}

func (c *Config) token(name, prefix string) (identity.Issued, error) {
	raw, err := c.secret(name)
	if err != nil {
		return identity.Issued{}, err
	}
	token, ok := identity.ParseToken(prefix, raw)
	if !ok {
		return identity.Issued{}, fmt.Errorf("secret file %s does not hold a valid token", name)
	}
	return token, nil
}
