// Command dualexe post-processes the Windows update archive of a build so it
// carries two copies of the app's main executable: the canonical one (Vane.exe)
// and the legacy name (x-chat.exe) that installs upgraded in-app are still
// running.
//
// mygo's updater deliberately keeps the name of the *running* executable when
// it installs an update (updater.go swapFiles). In 0.0.23 the rebrand renamed
// x-chat.exe to Vane.exe, so installs that upgraded in app kept launching the
// old x-chat.exe and saw the same update prompt forever. Shipping both names
// in the archive lets swapFiles replace whichever one the user is running:
// the matching name is moved aside and the new binary takes its place, while
// the other name is simply added. Both user groups reach the new version.
//
// This command runs in CI after `mygo build -platform windows/amd64` (without
// -upload) and before the artifacts are uploaded. It rebuilds only the Windows
// update archive and its manifest, re-signing them with the same private key
// mygo used, so the signed-update chain stays intact. macOS and Linux builds
// are untouched.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// manifest mirrors the subset of mygo's update-<target>.json that this tool
// rewrites. Unknown fields are preserved verbatim so future mygo fields do
// not get dropped.
type manifest struct {
	fields map[string]json.RawMessage
}

func (m *manifest) UnmarshalJSON(b []byte) error {
	return json.Unmarshal(b, &m.fields)
}

func (m *manifest) MarshalJSON() ([]byte, error) {
	return json.Marshal(m.fields)
}

func (m *manifest) stringField(k string) string {
	raw, ok := m.fields[k]
	if !ok {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

func (m *manifest) setField(k string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	m.fields[k] = b
	return nil
}

type entry struct {
	name string
	mode fs.FileMode
	data []byte
	link string
}

func main() {
	dir := flag.String("dir", "", "build directory holding the Windows artifacts (default build/windows-amd64)")
	archive := flag.String("archive", "", "archive file name to patch (default: read from update-windows-amd64.json)")
	canonical := flag.String("canonical", "Vane.exe", "canonical executable name in the archive")
	legacy := flag.String("legacy", "x-chat.exe", "legacy executable name to add")
	checksumsOnly := flag.Bool("checksums-only", false, "only refresh SHA256SUMS for the already-patched archive")
	flag.Parse()

	if *checksumsOnly {
		if err := refreshChecksums(*dir, *archive); err != nil {
			fmt.Fprintln(os.Stderr, "dualexe:", err)
			os.Exit(1)
		}
		return
	}

	if err := run(*dir, *archive, *canonical, *legacy); err != nil {
		fmt.Fprintln(os.Stderr, "dualexe:", err)
		os.Exit(1)
	}
}

func run(dir, archiveName, canonical, legacy string) error {
	if dir == "" {
		dir = filepath.Join("build", "windows-amd64")
	}
	if runtime.GOOS != "windows" && os.Getenv("DUALEXE_ALLOW_NONWINDOWS") == "" {
		// The tool is platform agnostic; the guard only stops accidental local
		// runs against a Linux/macOS build directory. CI sets the env because
		// the Windows build artifacts are produced on a windows-latest runner.
		return errors.New("refusing to run outside Windows; set DUALEXE_ALLOW_NONWINDOWS=1 to override")
	}

	manifestPath := filepath.Join(dir, "update-windows-amd64.json")
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("read manifest: %w", err)
	}
	var m manifest
	if err := json.Unmarshal(manifestBytes, &m); err != nil {
		return fmt.Errorf("parse manifest: %w", err)
	}
	if archiveName == "" {
		url := m.stringField("url")
		if url == "" {
			return errors.New("manifest has no url")
		}
		archiveName = filepath.Base(url)
	}

	archivePath := filepath.Join(dir, archiveName)
	entries, err := readArchive(archivePath)
	if err != nil {
		return fmt.Errorf("read archive: %w", err)
	}
	if _, ok := entries[canonical]; !ok {
		return fmt.Errorf("archive has no %s", canonical)
	}
	if _, ok := entries[legacy]; ok {
		return fmt.Errorf("archive already has %s; nothing to patch", legacy)
	}
	primary := entries[canonical]
	entries[legacy] = entry{name: legacy, mode: primary.mode, data: bytes.Clone(primary.data)}

	// mygo's .mygo-files lists every installed entry (including itself). Add
	// the legacy name so the next update knows to replace/remove it too.
	const fileList = ".mygo-files"
	names := make([]string, 0, len(entries))
	for name := range entries {
		if name != fileList {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	names = append(names, fileList)
	entries[fileList] = entry{name: fileList, mode: 0o644, data: []byte(strings.Join(names, "\n") + "\n")}

	var archive bytes.Buffer
	if err := writeArchive(&archive, entries); err != nil {
		return fmt.Errorf("write archive: %w", err)
	}
	data := archive.Bytes()
	if err := os.WriteFile(archivePath, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", archiveName, err)
	}

	// Refresh the archive's line in SHA256SUMS so the release's checksums
	// still match the rebuilt archive. mygo's checksums file is cumulative
	// across platforms, so only this archive's line is rewritten.
	if sums := filepath.Join(dir, "SHA256SUMS"); fileExists(sums) {
		if err := updateChecksums(sums, archiveName, data); err != nil {
			return fmt.Errorf("update SHA256SUMS: %w", err)
		}
	}

	keyText := os.Getenv("MYGO_UPDATER_PRIVATE_KEY")
	if keyText == "" {
		return errors.New("MYGO_UPDATER_PRIVATE_KEY is not set")
	}
	key, err := parsePrivateKey(keyText)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	if err := m.setField("size", int64(len(data))); err != nil {
		return err
	}
	// mygo built deltas from a stage without the legacy name, and the updater
	// prefers a matching delta over the full archive: drop them so every
	// Windows install gets the archive that carries both names.
	delete(m.fields, "deltas")
	if err := m.setField("signature", base64.StdEncoding.EncodeToString(ed25519.Sign(key, sum[:]))); err != nil {
		return err
	}
	out, err := json.MarshalIndent(m.fields, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(manifestPath, append(out, '\n'), 0o644); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	fmt.Printf("dualexe: added %s to %s (%d entries, %d bytes)\n", legacy, archiveName, len(names)-1, len(data))
	return nil
}

func refreshChecksums(dir, archiveName string) error {
	if dir == "" {
		dir = filepath.Join("build", "windows-amd64")
	}
	if archiveName == "" {
		manifestBytes, err := os.ReadFile(filepath.Join(dir, "update-windows-amd64.json"))
		if err != nil {
			return fmt.Errorf("read manifest: %w", err)
		}
		var m manifest
		if err := json.Unmarshal(manifestBytes, &m); err != nil {
			return fmt.Errorf("parse manifest: %w", err)
		}
		url := m.stringField("url")
		if url == "" {
			return errors.New("manifest has no url")
		}
		archiveName = filepath.Base(url)
	}
	archivePath := filepath.Join(dir, archiveName)
	data, err := os.ReadFile(archivePath)
	if err != nil {
		return fmt.Errorf("read archive: %w", err)
	}
	return updateChecksums(filepath.Join(dir, "SHA256SUMS"), archiveName, data)
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func updateChecksums(path, archiveName string, data []byte) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	raw := strings.TrimRight(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	var lines []string
	if raw != "" {
		lines = strings.Split(raw, "\n")
	}
	found := false
	for i, line := range lines {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == archiveName {
			lines[i] = sum + "  " + archiveName
			found = true
		}
	}
	if !found {
		lines = append(lines, sum+"  "+archiveName)
	}
	return os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func parsePrivateKey(s string) (ed25519.PrivateKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid update private key")
	}
	return ed25519.PrivateKey(b), nil
}

func readArchive(path string) (map[string]entry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	out := map[string]entry{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		out[h.Name] = entry{name: h.Name, mode: fs.FileMode(h.Mode), data: data, link: h.Linkname}
	}
	return out, nil
}

func writeArchive(w io.Writer, entries map[string]entry) error {
	gz, err := gzip.NewWriterLevel(w, gzip.BestCompression)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(gz)
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		e := entries[name]
		hdr := &tar.Header{
			Name:     name,
			Mode:     int64(e.mode.Perm()),
			Typeflag: tar.TypeReg,
			Size:     int64(len(e.data)),
			Uid:      0,
			Gid:      0,
			Uname:    "",
			Gname:    "",
		}
		if e.link != "" {
			hdr.Typeflag = tar.TypeSymlink
			hdr.Linkname = e.link
			hdr.Size = 0
		}
		if strings.HasSuffix(name, "/") {
			hdr.Typeflag = tar.TypeDir
			hdr.Mode = int64(e.mode.Perm() | fs.ModeDir)
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeReg {
			if _, err := tw.Write(e.data); err != nil {
				return err
			}
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}
