package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildSampleArchive(t *testing.T, path string, entries []struct {
	name     string
	typeflag byte
	mode     int64
	data     []byte
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{
			Name:     e.name,
			Typeflag: e.typeflag,
			Mode:     e.mode,
			Size:     int64(len(e.data)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write header %s: %v", e.name, err)
		}
		if e.typeflag == tar.TypeReg {
			if _, err := tw.Write(e.data); err != nil {
				t.Fatalf("write body %s: %v", e.name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gz: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	return buf.Bytes()
}

func TestRunPatchesArchiveManifestAndChecksums(t *testing.T) {
	t.Setenv("DUALEXE_ALLOW_NONWINDOWS", "1")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	t.Setenv("MYGO_UPDATER_PRIVATE_KEY", base64.StdEncoding.EncodeToString(priv))

	dir := t.TempDir()
	archiveName := "Vane-0.0.24-windows-amd64.tar.gz"
	archivePath := filepath.Join(dir, archiveName)
	exeBytes := []byte("MZ-fake-vane-binary-payload")
	origArchive := buildSampleArchive(t, archivePath, []struct {
		name     string
		typeflag byte
		mode     int64
		data     []byte
	}{
		{name: "Vane.exe", typeflag: tar.TypeReg, mode: 0o755, data: exeBytes},
		{name: "resources/", typeflag: tar.TypeDir, mode: 0o755},
		{name: "resources/readme.txt", typeflag: tar.TypeReg, mode: 0o644, data: []byte("hello")},
		{name: ".mygo-files", typeflag: tar.TypeReg, mode: 0o644, data: []byte("Vane.exe\nresources/\nresources/readme.txt\n.mygo-files\n")},
	})

	manifestPath := filepath.Join(dir, "update-windows-amd64.json")
	origManifest := fmt.Sprintf(`{
  "version": "0.0.24",
  "url": "https://github.com/antdv-next/vane/releases/download/v0.0.24/%s",
  "size": %d,
  "signature": "stale",
  "deltas": {
    "0.0.23": { "url": "https://example.com/delta.patch", "size": 123, "signature": "sig" }
  }
}
`, archiveName, len(origArchive))
	if err := os.WriteFile(manifestPath, []byte(origManifest), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	otherLine := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef  Vane-0.0.24-darwin-arm64.tar.gz"
	sumsPath := filepath.Join(dir, "SHA256SUMS")
	if err := os.WriteFile(sumsPath, []byte(otherLine+"\n"+"deadbeef  "+archiveName+"\n"), 0o644); err != nil {
		t.Fatalf("write SHA256SUMS: %v", err)
	}

	if err := run(dir, "", "Vane.exe", "x-chat.exe"); err != nil {
		t.Fatalf("run() failed: %v", err)
	}

	patchedBytes, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatalf("read patched archive: %v", err)
	}

	// Inspect tar entries directly so directory Typeflag is verified too.
	gz, err := gzip.NewReader(bytes.NewReader(patchedBytes))
	if err != nil {
		t.Fatalf("open patched gz: %v", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	gotType := map[string]byte{}
	gotData := map[string][]byte{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read tar: %v", err)
		}
		gotType[h.Name] = h.Typeflag
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("read tar body %s: %v", h.Name, err)
		}
		gotData[h.Name] = data
	}

	if !bytes.Equal(gotData["Vane.exe"], exeBytes) {
		t.Fatalf("Vane.exe content changed")
	}
	if !bytes.Equal(gotData["x-chat.exe"], exeBytes) {
		t.Fatalf("x-chat.exe content does not match Vane.exe")
	}
	if gotType["resources/"] != tar.TypeDir {
		t.Fatalf("resources/ expected TypeDir, got %v", gotType["resources/"])
	}
	fileList := string(gotData[".mygo-files"])
	for _, want := range []string{"Vane.exe", "x-chat.exe", "resources/", "resources/readme.txt", ".mygo-files"} {
		if !strings.Contains(fileList, want+"\n") {
			t.Fatalf(".mygo-files missing %q:\n%s", want, fileList)
		}
	}

	// Manifest: size + signature match patched archive, deltas dropped, unknown fields kept.
	manifestRaw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read patched manifest: %v", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(manifestRaw, &fields); err != nil {
		t.Fatalf("unmarshal patched manifest: %v", err)
	}
	if _, hasDeltas := fields["deltas"]; hasDeltas {
		t.Fatalf("manifest still contains deltas field")
	}
	var gotVersion string
	if err := json.Unmarshal(fields["version"], &gotVersion); err != nil || gotVersion != "0.0.24" {
		t.Fatalf("expected version 0.0.24 preserved, got %q (err=%v)", gotVersion, err)
	}
	var gotSize int64
	if err := json.Unmarshal(fields["size"], &gotSize); err != nil || gotSize != int64(len(patchedBytes)) {
		t.Fatalf("manifest size %d != archive size %d", gotSize, len(patchedBytes))
	}
	var gotSigB64 string
	if err := json.Unmarshal(fields["signature"], &gotSigB64); err != nil {
		t.Fatalf("unmarshal signature: %v", err)
	}
	sig, err := base64.StdEncoding.DecodeString(gotSigB64)
	if err != nil {
		t.Fatalf("decode signature: %v", err)
	}
	sum := sha256.Sum256(patchedBytes)
	if !ed25519.Verify(pub, sum[:], sig) {
		t.Fatalf("manifest signature failed ed25519 verification")
	}

	// SHA256SUMS: Windows line updated, macOS line preserved, no extra blank lines.
	sumsBytes, err := os.ReadFile(sumsPath)
	if err != nil {
		t.Fatalf("read SHA256SUMS: %v", err)
	}
	wantSums := fmt.Sprintf("%s\n%x  %s\n", otherLine, sum, archiveName)
	if string(sumsBytes) != wantSums {
		t.Fatalf("SHA256SUMS mismatch:\ngot:\n%q\nwant:\n%q", string(sumsBytes), wantSums)
	}

	// refreshChecksums refreshes a freshly downloaded SHA256SUMS containing another platform.
	linuxLine := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210  Vane-0.0.24-linux-amd64.tar.gz"
	if err := os.WriteFile(sumsPath, []byte(otherLine+"\n"+linuxLine+"\n"+"stale  "+archiveName+"\n"), 0o644); err != nil {
		t.Fatalf("rewrite SHA256SUMS: %v", err)
	}
	if err := refreshChecksums(dir, ""); err != nil {
		t.Fatalf("refreshChecksums() failed: %v", err)
	}
	refreshedBytes, err := os.ReadFile(sumsPath)
	if err != nil {
		t.Fatalf("read refreshed SHA256SUMS: %v", err)
	}
	wantRefreshed := fmt.Sprintf("%s\n%s\n%x  %s\n", otherLine, linuxLine, sum, archiveName)
	if string(refreshedBytes) != wantRefreshed {
		t.Fatalf("refreshed SHA256SUMS mismatch:\ngot:\n%q\nwant:\n%q", string(refreshedBytes), wantRefreshed)
	}
}

func TestRunErrorsOnMissingCanonicalOrAlreadyPatched(t *testing.T) {
	t.Setenv("DUALEXE_ALLOW_NONWINDOWS", "1")
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	t.Setenv("MYGO_UPDATER_PRIVATE_KEY", base64.StdEncoding.EncodeToString(priv))

	dir := t.TempDir()
	archiveName := "Vane-0.0.24-windows-amd64.tar.gz"
	archivePath := filepath.Join(dir, archiveName)
	manifestPath := filepath.Join(dir, "update-windows-amd64.json")
	if err := os.WriteFile(manifestPath, []byte(fmt.Sprintf(`{"url":"https://example.com/%s"}`, archiveName)), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	buildSampleArchive(t, archivePath, []struct {
		name     string
		typeflag byte
		mode     int64
		data     []byte
	}{
		{name: "other.exe", typeflag: tar.TypeReg, mode: 0o755, data: []byte("x")},
	})
	if err := run(dir, "", "Vane.exe", "x-chat.exe"); err == nil || !strings.Contains(err.Error(), "no Vane.exe") {
		t.Fatalf("expected missing canonical error, got %v", err)
	}

	buildSampleArchive(t, archivePath, []struct {
		name     string
		typeflag byte
		mode     int64
		data     []byte
	}{
		{name: "Vane.exe", typeflag: tar.TypeReg, mode: 0o755, data: []byte("x")},
		{name: "x-chat.exe", typeflag: tar.TypeReg, mode: 0o755, data: []byte("x")},
	})
	if err := run(dir, "", "Vane.exe", "x-chat.exe"); err == nil || !strings.Contains(err.Error(), "already has x-chat.exe") {
		t.Fatalf("expected already-patched error, got %v", err)
	}
}
