package cfgpkg

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

func key(t *testing.T) (ed25519.PrivateKey, Trust) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return priv, Trust{KeyID(pub): pub}
}

func raw(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "configs", name+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func build(t *testing.T, name string, priv ed25519.PrivateKey) []byte {
	t.Helper()
	m, files, err := Contents(raw(t, name), Manifest{Tool: "test", CreatedBy: "tester", CreatedAt: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)},
		map[string][]byte{IOListFile: []byte("io\n")})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Build(m, files, priv)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Every example config packs, verifies and validates.
func TestRoundTrip(t *testing.T) {
	priv, trust := key(t)
	for _, name := range []string{"1x10", "1x40", "2x20", "4x10"} {
		p, err := Read(build(t, name, priv))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := p.Verify(trust); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		c, err := Validate(p)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		m := p.Manifest
		if m.SiteID != "bench-mine" || m.ProgramVersion != contract.ProgramVersion || m.ParamsChecksum != ChecksumHex(c.Params.Checksum()) || len(c.Sheets) != len(c.Config.Site.Banks)+1 {
			t.Errorf("%s: manifest %+v", name, m)
		}
	}
}

// rezip rebuilds a package zip, changing files on the way.
func rezip(t *testing.T, pkg []byte, change func(name string, data []byte) []byte, add map[string][]byte) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(pkg), int64(len(pkg)))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range zr.File {
		rc, _ := f.Open()
		var b bytes.Buffer
		b.ReadFrom(rc)
		rc.Close()
		w, _ := zw.Create(f.Name)
		w.Write(change(f.Name, b.Bytes()))
	}
	for n, d := range add {
		w, _ := zw.Create(n)
		w.Write(d)
	}
	zw.Close()
	return buf.Bytes()
}

func TestTamperingIsRefused(t *testing.T) {
	priv, trust := key(t)
	pkg := build(t, "2x20", priv)
	same := func(_ string, d []byte) []byte { return d }

	cases := []struct {
		name string
		pkg  []byte
		want error
	}{
		{"config edited", rezip(t, pkg, func(n string, d []byte) []byte {
			if n == ConfigFile {
				return bytes.Replace(d, []byte("flush_s: 60"), []byte("flush_s: 61"), 1)
			}
			return d
		}, nil), ErrTampered},
		{"manifest edited", rezip(t, pkg, func(n string, d []byte) []byte {
			if n == ManifestFile {
				return bytes.Replace(d, []byte(`"config_version": 1`), []byte(`"config_version": 2`), 1)
			}
			return d
		}, nil), ErrBadSignature},
		{"file added", rezip(t, pkg, same, map[string][]byte{"extra.txt": []byte("hi")}), ErrTampered},
	}
	for _, tc := range cases {
		p, err := Read(tc.pkg)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if err := p.Verify(trust); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}

	_, other := key(t)
	p, _ := Read(pkg)
	if err := p.Verify(other); !errors.Is(err, ErrUntrustedKey) {
		t.Errorf("untrusted key: %v", err)
	}
	if _, err := Read(rezip(t, pkg, same, map[string][]byte{"../evil": []byte("x")})); err == nil {
		t.Error("path traversal name accepted")
	}
	if _, err := Read([]byte("not a zip")); err == nil {
		t.Error("garbage accepted")
	}
}

// A package whose parts disagree, or that needs another PLC program, is
// refused even though it is correctly signed.
func TestValidateRefusesInconsistentPackages(t *testing.T) {
	priv, trust := key(t)
	sign := func(mut func(m *Manifest, files map[string][]byte)) *Package {
		m, files, err := Contents(raw(t, "2x20"), Manifest{Tool: "test"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		mut(&m, files)
		b, err := Build(m, files, priv)
		if err != nil {
			t.Fatal(err)
		}
		p, err := Read(b)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Verify(trust); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, tc := range []struct {
		name, want string
		mut        func(m *Manifest, files map[string][]byte)
	}{
		{"program", "program v1", func(m *Manifest, _ map[string][]byte) { m.ProgramVersion = 1 }},
		{"site", `site "other"`, func(m *Manifest, _ map[string][]byte) { m.SiteID = "other" }},
		{"params", "params.json doesn't match", func(_ *Manifest, f map[string][]byte) {
			f[ParamsFile] = bytes.Replace(f[ParamsFile], []byte(`"FlushS": 60`), []byte(`"FlushS": 30`), 1)
		}},
		{"checksum", "manifest says", func(m *Manifest, _ map[string][]byte) { m.ParamsChecksum = "00000000" }},
		{"pid", "pid.json differs", func(_ *Manifest, f map[string][]byte) {
			f[PIDFile] = bytes.Replace(f[PIDFile], []byte(`"Sample pump"`), []byte(`"Pump"`), 1)
		}},
	} {
		_, err := Validate(sign(tc.mut))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestKeys(t *testing.T) {
	dir := t.TempDir()
	priv, pub := filepath.Join(dir, "k", "dev.key"), filepath.Join(dir, "trust", "dev.pub")
	pk, err := GenerateKey(priv, pub)
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(priv); fi.Mode().Perm() != 0o600 {
		t.Errorf("private key mode %v", fi.Mode().Perm())
	}
	if _, err := GenerateKey(priv, pub); err == nil {
		t.Error("overwrote an existing signing key")
	}
	k, err := LoadPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	trust, err := LoadTrust(filepath.Join(dir, "trust"))
	if err != nil || trust[KeyID(pk)] == nil || len(trust) != 1 {
		t.Fatalf("trust %v %v", trust, err)
	}
	p, err := Read(build(t, "1x10", k))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Verify(trust); err != nil {
		t.Error(err)
	}
	if empty, err := LoadTrust(filepath.Join(dir, "none")); err != nil || len(empty) != 0 {
		t.Errorf("missing trust dir: %v %v", empty, err)
	}
}
