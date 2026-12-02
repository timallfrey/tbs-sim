// Package cfgpkg is the signed config package (PLAN.md §15.3): the only way
// engineering config reaches a site server.
//
// A package (.tbspkg) is a zip of flat files. manifest.json names the site,
// the config version, the standard design revision and PLC program version
// it was built for, and the SHA-256 of every other file. manifest.sig is an
// Ed25519 signature over the exact manifest bytes. Verify checks the
// signature against the site's trusted keys, then every file against the
// manifest, and that nothing extra is in the zip. What the files mean (the
// config, the P&ID, the parameters) is checked by the server's validation,
// not here.
package cfgpkg

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"time"
)

// Format is the package format version this code writes and reads.
const Format = 1

// File names inside a package.
const (
	ManifestFile  = "manifest.json"
	SignatureFile = "manifest.sig"
	ConfigFile    = "config.yaml"      // the engineering config
	PIDFile       = "pid.json"         // the generated P&ID sheets, overrides applied
	ParamsFile    = "params.json"      // PLC parameter defaults (checked against config.yaml)
	SpecFile      = "spec.yaml"        // the Engineering Tool spec it came from
	IOListFile    = "io-list.csv"      // for people
	ChecklistFile = "commissioning.md" // for people
)

// Required files every package carries besides the manifest and signature.
var Required = []string{ConfigFile, PIDFile, ParamsFile}

// MaxSize bounds a package and each file in it.
const MaxSize = 20 << 20

// Manifest describes a package. Its exact bytes are what is signed.
type Manifest struct {
	Format         int               `json:"format"`
	SiteID         string            `json:"site_id"`
	SiteName       string            `json:"site_name"`
	ConfigVersion  int               `json:"config_version"`
	Design         Design            `json:"design"`
	ProgramVersion int               `json:"program_version"` // standard PLC program it needs
	ParamsChecksum string            `json:"params_checksum"` // hex, as the PLC reports it
	Tool           string            `json:"tool"`
	CreatedBy      string            `json:"created_by"`
	CreatedAt      time.Time         `json:"created_at"`
	Note           string            `json:"note,omitempty"`
	Files          map[string]string `json:"files"` // name → SHA-256 hex
}

// Design names the standard design revision a package was built from.
// Empty for a package made straight from a hand-written config (bench).
type Design struct {
	Name     string `json:"name"`
	Revision int    `json:"revision"`
}

func (d Design) String() string {
	if d.Name == "" {
		return "none (hand-written config)"
	}
	return fmt.Sprintf("%s rev %d", d.Name, d.Revision)
}

// Signature is manifest.sig.
type Signature struct {
	Alg   string `json:"alg"` // "ed25519"
	KeyID string `json:"key_id"`
	Sig   []byte `json:"sig"`
}

// Package is a read (not yet verified) package.
type Package struct {
	Manifest    Manifest
	ManifestRaw []byte
	Signature   Signature
	Files       map[string][]byte // everything except manifest and signature
}

// File returns a file's contents, or nil.
func (p *Package) File(name string) []byte { return p.Files[name] }

// Hash returns the hex SHA-256 of data.
func Hash(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

var fileName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// Build signs a package: it fills in the manifest's format and file
// hashes, signs the manifest, and returns the zip bytes.
func Build(m Manifest, files map[string][]byte, key ed25519.PrivateKey) ([]byte, error) {
	for _, name := range Required {
		if len(files[name]) == 0 {
			return nil, fmt.Errorf("package needs %s", name)
		}
	}
	m.Format = Format
	m.Files = map[string]string{}
	for name, data := range files {
		if !fileName.MatchString(name) || name == ManifestFile || name == SignatureFile {
			return nil, fmt.Errorf("bad file name %q", name)
		}
		m.Files[name] = Hash(data)
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	sig, err := json.MarshalIndent(Signature{Alg: "ed25519", KeyID: KeyID(key.Public().(ed25519.PublicKey)), Sig: ed25519.Sign(key, raw)}, "", "  ")
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	put := func(name string, data []byte) error {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: m.CreatedAt})
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	slices.Sort(names)
	if err := errors.Join(put(ManifestFile, raw), put(SignatureFile, sig)); err != nil {
		return nil, err
	}
	for _, n := range names {
		if err := put(n, files[n]); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Read parses a package without trusting it: flat, unique, bounded files,
// a manifest and a signature. Call Verify before using anything in it.
func Read(data []byte) (*Package, error) {
	if len(data) > MaxSize {
		return nil, fmt.Errorf("package is %d bytes; the limit is %d", len(data), MaxSize)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("not a config package: %w", err)
	}
	p := &Package{Files: map[string][]byte{}}
	seen := map[string]bool{}
	for _, f := range zr.File {
		if !fileName.MatchString(f.Name) {
			return nil, fmt.Errorf("package contains a bad file name %q", f.Name)
		}
		if seen[f.Name] {
			return nil, fmt.Errorf("package contains %s twice", f.Name)
		}
		seen[f.Name] = true
		if f.UncompressedSize64 > MaxSize {
			return nil, fmt.Errorf("%s is too large", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}
		b, err := io.ReadAll(io.LimitReader(rc, MaxSize+1))
		rc.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}
		if len(b) > MaxSize {
			return nil, fmt.Errorf("%s is too large", f.Name)
		}
		switch f.Name {
		case ManifestFile:
			p.ManifestRaw = b
		case SignatureFile:
			if err := json.Unmarshal(b, &p.Signature); err != nil {
				return nil, fmt.Errorf("%s: %w", SignatureFile, err)
			}
		default:
			p.Files[f.Name] = b
		}
	}
	if p.ManifestRaw == nil || p.Signature.Sig == nil {
		return nil, errors.New("package has no manifest or no signature")
	}
	dec := json.NewDecoder(bytes.NewReader(p.ManifestRaw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p.Manifest); err != nil {
		return nil, fmt.Errorf("%s: %w", ManifestFile, err)
	}
	if p.Manifest.Format != Format {
		return nil, fmt.Errorf("package format %d; this server reads format %d", p.Manifest.Format, Format)
	}
	return p, nil
}

// Errors returned by Verify, for callers that report them differently.
var (
	ErrUntrustedKey = errors.New("package is signed with a key this site doesn't trust")
	ErrBadSignature = errors.New("package signature is not valid: it was changed after signing, or not signed by this key")
	ErrTampered     = errors.New("package contents don't match its signed manifest")
)

// Verify checks the signature against the trusted keys, then every file
// against the signed manifest. Only after it passes may the contents be used.
func (p *Package) Verify(trust Trust) error {
	if p.Signature.Alg != "ed25519" {
		return fmt.Errorf("%w: algorithm %q", ErrBadSignature, p.Signature.Alg)
	}
	pub, ok := trust[p.Signature.KeyID]
	if !ok {
		return fmt.Errorf("%w (key %s)", ErrUntrustedKey, p.Signature.KeyID)
	}
	if !ed25519.Verify(pub, p.ManifestRaw, p.Signature.Sig) {
		return ErrBadSignature
	}
	for name, want := range p.Manifest.Files {
		data, ok := p.Files[name]
		if !ok {
			return fmt.Errorf("%w: %s is missing", ErrTampered, name)
		}
		if Hash(data) != want {
			return fmt.Errorf("%w: %s was changed", ErrTampered, name)
		}
	}
	for name := range p.Files {
		if _, ok := p.Manifest.Files[name]; !ok {
			return fmt.Errorf("%w: %s isn't in the manifest", ErrTampered, name)
		}
	}
	for _, name := range Required {
		if _, ok := p.Files[name]; !ok {
			return fmt.Errorf("package has no %s", name)
		}
	}
	return nil
}
