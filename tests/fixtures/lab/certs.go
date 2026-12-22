package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	certificateLifetime = 365 * 24 * time.Hour
	stagingName         = ".lab-material.partial"
)

// leaf describes one certificate and its private key.
type leaf struct {
	name  string // File name without extension.
	cn    string
	hosts []string
	usage x509.ExtKeyUsage
}

var secretFiles = []string{
	"tickets_read.token", "tickets_write.token", "oidc_console.secret", "mcp_reader.secret", "mcp_stranger.secret",
}

func runCerts(args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("certs", flag.ContinueOnError)
	dir := set.String("dir", "", "directory for the files, created when it is absent")
	ticketsHost := set.String("tickets-host", "tickets", "host name of the ticket API besides localhost")
	evidenceHost := set.String("evidence-host", "aegis", "host name of the evidence listener besides localhost")
	verifierName := set.String("verifier-name", "lab-verifier", "common name of the verifier's client certificate")
	if err := parse(set, args, stderr, "dir", "tickets-host", "evidence-host", "verifier-name"); err != nil {
		return err
	}
	leaves := []leaf{
		{"tickets_tls", *ticketsHost, []string{*ticketsHost, "localhost"}, x509.ExtKeyUsageServerAuth},
		{"evidence_tls", *evidenceHost, []string{*evidenceHost, "localhost"}, x509.ExtKeyUsageServerAuth},
		{"verifier_client", *verifierName, nil, x509.ExtKeyUsageClientAuth},
	}
	created, err := ensureMaterial(*dir, leaves, time.Now())
	if err != nil {
		return err
	}
	if created {
		fmt.Fprintf(stdout, "created %d files in %s\n", len(materialFiles(leaves)), *dir)
	} else {
		fmt.Fprintf(stdout, "the set in %s is complete and was left unchanged\n", *dir)
	}
	return nil
}

func materialFiles(leaves []leaf) []string {
	names := []string{"lab_ca.crt"}
	for _, l := range leaves {
		names = append(names, l.name+".crt", l.name+".key")
	}
	return append(names, secretFiles...)
}

// ensureMaterial creates the whole set or nothing. It leaves a complete, usable
// set alone and refuses a partial one.
func ensureMaterial(dir string, leaves []leaf, now time.Time) (created bool, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, fmt.Errorf("create the directory: %w", err)
	}
	// Creating the staging directory is atomic, so it also excludes a second run.
	staging := filepath.Join(dir, stagingName)
	if err := os.Mkdir(staging, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return false, fmt.Errorf("another run is active or was interrupted; if none is active, delete %s and retry", staging)
		}
		return false, fmt.Errorf("create the staging directory: %w", err)
	}
	defer os.RemoveAll(staging)

	names := materialFiles(leaves)
	var missing []string
	for _, name := range names {
		info, err := os.Lstat(filepath.Join(dir, name))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			missing = append(missing, name)
		case err != nil:
			return false, fmt.Errorf("inspect the directory: %w", err)
		case !info.Mode().IsRegular():
			return false, fmt.Errorf("%s is not a regular file", name)
		}
	}
	if len(missing) == 0 {
		return false, checkMaterial(dir, leaves, now)
	}
	if len(missing) < len(names) {
		return false, fmt.Errorf("the set is incomplete, nothing was changed; missing: %s", strings.Join(missing, ", "))
	}

	files, err := generate(leaves, now)
	if err != nil {
		return false, err
	}
	for _, name := range names {
		if err := writeFile(filepath.Join(staging, name), files[name]); err != nil {
			return false, err
		}
	}
	var moved []string
	for _, name := range names {
		target := filepath.Join(dir, name)
		if err := os.Rename(filepath.Join(staging, name), target); err != nil {
			for _, done := range moved {
				os.Remove(done)
			}
			return false, fmt.Errorf("move %s into place: %w", name, err)
		}
		moved = append(moved, target)
	}
	return true, nil
}

func writeFile(path string, content []byte) error {
	mode := os.FileMode(0o600)
	if filepath.Ext(path) == ".crt" {
		mode = 0o644
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("create a file: %w", err)
	}
	_, err = f.Write(content)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	return nil
}

// generate returns the content of every file. The CA key exists only inside
// this function.
func generate(leaves []leaf, now time.Time) (map[string][]byte, error) {
	files := map[string][]byte{}
	authorityKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate the CA key: %w", err)
	}
	authority := &x509.Certificate{
		Subject:               pkix.Name{CommonName: "Aegis synthetic lab CA"},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(certificateLifetime),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	authorityDER, err := x509.CreateCertificate(rand.Reader, authority, authority, &authorityKey.PublicKey, authorityKey)
	if err != nil {
		return nil, fmt.Errorf("create the CA certificate: %w", err)
	}
	parent, err := x509.ParseCertificate(authorityDER)
	if err != nil {
		return nil, fmt.Errorf("read back the CA certificate: %w", err)
	}
	files["lab_ca.crt"] = encodePEM("CERTIFICATE", authorityDER)

	for _, l := range leaves {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, fmt.Errorf("generate a key for %s: %w", l.name, err)
		}
		der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
			Subject:               pkix.Name{CommonName: l.cn},
			DNSNames:              l.hosts,
			NotBefore:             authority.NotBefore,
			NotAfter:              authority.NotAfter,
			KeyUsage:              x509.KeyUsageDigitalSignature,
			ExtKeyUsage:           []x509.ExtKeyUsage{l.usage},
			BasicConstraintsValid: true,
		}, parent, &key.PublicKey, authorityKey)
		if err != nil {
			return nil, fmt.Errorf("create the certificate for %s: %w", l.name, err)
		}
		keyDER, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return nil, fmt.Errorf("encode the key for %s: %w", l.name, err)
		}
		files[l.name+".crt"] = encodePEM("CERTIFICATE", der)
		files[l.name+".key"] = encodePEM("PRIVATE KEY", keyDER)
	}
	for _, name := range secretFiles {
		var b [32]byte
		rand.Read(b[:]) // Never returns an error; it stops the process instead.
		files[name] = []byte(hex.EncodeToString(b[:]) + "\n")
	}
	return files, nil
}

func encodePEM(kind string, der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der})
}

// checkMaterial confirms that an existing set still works with the requested
// names. A silently expired or mismatched certificate is hard to diagnose later.
func checkMaterial(dir string, leaves []leaf, now time.Time) error {
	authority, err := os.ReadFile(filepath.Join(dir, "lab_ca.crt"))
	if err != nil {
		return fmt.Errorf("read the CA certificate: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(authority) {
		return errors.New("lab_ca.crt holds no certificate")
	}
	for _, l := range leaves {
		pair, err := tls.LoadX509KeyPair(filepath.Join(dir, l.name+".crt"), filepath.Join(dir, l.name+".key"))
		if err != nil {
			return fmt.Errorf("%s.crt and %s.key do not belong together: %w", l.name, l.name, err)
		}
		_, err = pair.Leaf.Verify(x509.VerifyOptions{Roots: roots, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{l.usage}})
		for _, host := range l.hosts {
			err = errors.Join(err, pair.Leaf.VerifyHostname(host))
		}
		if pair.Leaf.Subject.CommonName != l.cn {
			err = errors.Join(err, errors.New("it names another subject"))
		}
		if err != nil {
			return fmt.Errorf("%s.crt cannot be used; delete the whole set to create a new one: %w", l.name, err)
		}
	}
	for _, name := range secretFiles {
		if _, err := readSecret(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}
