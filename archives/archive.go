package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"time"
)

const (
	manifestName = "manifest.json"
	licenseName  = "LICENSE"
	noticeName   = "NOTICE"
)

// manifest is the archive's record of what the binary is. It sits under the
// archive's signature, which is what binds a version to a binary: the signing
// identity names a workflow on main and no version.
type manifest struct {
	AgentType string `json:"agent_type"`
	Version   string `json:"version"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	// Files names every other entry, in order: the executable, LICENSE, and
	// NOTICE for an agent that has one. A verifier accepts exactly these, and
	// so needs no table of its own to know whether a NOTICE is missing.
	Files []string `json:"files"`
}

func (a agent) manifest(version string, p platform) manifest {
	return manifest{AgentType: a.AgentType, Version: version, OS: p.OS, Arch: p.Arch, Files: a.files()}
}

func (m manifest) encode() ([]byte, error) {
	b, err := json.Marshal(m)
	return append(b, '\n'), err
}

var elfMachines = map[string]elf.Machine{
	"amd64": elf.EM_X86_64,
	"arm64": elf.EM_AARCH64,
}

// checkMachine refuses a binary built for another architecture, which is what
// a pull that resolved to the wrong platform would yield.
func checkMachine(binary io.ReaderAt, arch string) error {
	f, err := elf.NewFile(binary)
	if err != nil {
		return fmt.Errorf("binary is not ELF: %w", err)
	}
	if want := elfMachines[arch]; f.Machine != want {
		return fmt.Errorf("binary is for %v, want %v (%s)", f.Machine, want, arch)
	}
	return nil
}

// entry is the content of one of a manifest's files.
type entry struct {
	size int64
	body io.Reader
}

func entryOf(b []byte) entry { return entry{int64(len(b)), bytes.NewReader(b)} }

// pack writes the archive, one entry for each of m.Files. Nothing but the
// manifest and those bytes reaches the output, so the same inputs give the
// same archive. The bytes also depend on this Go release's compressor;
// TestPackGolden fails when that changes them.
func pack(w io.Writer, m manifest, entries ...entry) error {
	if len(entries) != len(m.Files) {
		return fmt.Errorf("%d files for the entries %q", len(entries), m.Files)
	}
	head, err := m.encode()
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	// The manifest comes first so that a reader has it before unpacking
	// several hundred megabytes.
	names := append([]string{manifestName}, m.Files...)
	for i, f := range append([]entry{entryOf(head)}, entries...) {
		if err := writeEntry(tw, i, names[i], f); err != nil {
			return err
		}
	}
	return errors.Join(tw.Close(), gz.Close())
}

// writeEntry writes the archive's entry at index i: the manifest at 0, the
// executable at 1.
func writeEntry(tw *tar.Writer, i int, name string, f entry) error {
	mode := int64(0o644)
	if i == 1 {
		mode = 0o755
	}
	if err := tw.WriteHeader(&tar.Header{
		Typeflag: tar.TypeReg,
		Name:     name,
		Mode:     mode,
		Size:     f.size,
		ModTime:  time.Unix(0, 0),
		Format:   tar.FormatUSTAR,
	}); err != nil {
		return err
	}
	_, err := io.Copy(tw, f.body)
	return err
}

// contents is what an archive holds, by hash.
type contents struct {
	archiveSHA256 string
	archiveSize   int64
	sha256        map[string]string // of each of the manifest's files
	manifest      manifest
}

// read hashes an archive and its files. It refuses one that holds anything but
// the manifest and then exactly want, in that order, or whose manifest lists
// other files than it holds.
//
// A tar reader skips what it has no use for: metadata records, padding,
// whatever follows the end marker. So read also writes the archive again from
// what it parsed, and refuses one whose tar stream is not, byte for byte,
// that. Nothing can then be in an archive that read did not see.
func read(r io.Reader, want []string) (contents, error) {
	c := contents{sha256: map[string]string{}}
	sum := sha256.New()
	counted := &counter{w: sum}
	tee := io.TeeReader(r, counted)
	// A bufio.Reader is what gzip reads from directly, so it stops at the end
	// of its one member and what follows is still here to be seen.
	raw := bufio.NewReader(tee)
	gz, err := gzip.NewReader(raw)
	if err != nil {
		return c, fmt.Errorf("archive is damaged: %w", err)
	}
	if gz.Name != "" || gz.Comment != "" || len(gz.Extra) > 0 || !gz.ModTime.IsZero() {
		return c, errors.New("archive's gzip header carries data")
	}
	gz.Multistream(false)
	got, rewritten := sha256.New(), sha256.New()
	stream := io.TeeReader(gz, got)
	tr := tar.NewReader(stream)
	tw := tar.NewWriter(rewritten)
	for i, name := range append([]string{manifestName}, want...) {
		h, err := tr.Next()
		if err != nil {
			return c, fmt.Errorf("archive is damaged: entry %d: %w", i, err)
		}
		if h.Name != name || h.Typeflag != tar.TypeReg {
			return c, fmt.Errorf("archive entry %d is %q, want the file %q", i, h.Name, name)
		}
		if name == manifestName {
			if err := json.NewDecoder(tr).Decode(&c.manifest); err != nil {
				return c, fmt.Errorf("archive is damaged: %s: %w", manifestName, err)
			}
			head, err := c.manifest.encode()
			if err != nil {
				return c, err
			}
			if err := writeEntry(tw, i, name, entryOf(head)); err != nil {
				return c, err
			}
			if !slices.Equal(c.manifest.Files, want) {
				return c, fmt.Errorf("manifest lists %q, want %q", c.manifest.Files, want)
			}
			continue
		}
		file := sha256.New()
		if err := writeEntry(tw, i, name, entry{h.Size, io.TeeReader(tr, file)}); err != nil {
			return c, fmt.Errorf("archive is damaged: %w", err)
		}
		c.sha256[name] = hex.EncodeToString(file.Sum(nil))
	}
	if h, err := tr.Next(); err == nil {
		return c, fmt.Errorf("archive holds an extra entry %q", h.Name)
	} else if err != io.EOF {
		return c, fmt.Errorf("archive is damaged: %w", err)
	}
	// Read on to the end of the file: the gzip trailer holds the checksum, and
	// both hashes cover every byte.
	if _, err := io.Copy(io.Discard, stream); err != nil {
		return c, fmt.Errorf("archive is damaged: %w", err)
	}
	if err := tw.Close(); err != nil {
		return c, err
	}
	if !bytes.Equal(got.Sum(nil), rewritten.Sum(nil)) {
		return c, errors.New("archive is not, byte for byte, what this tool writes for its contents")
	}
	if n, err := io.Copy(io.Discard, raw); err != nil {
		return c, err
	} else if n > 0 {
		return c, errors.New("archive holds data after its gzip stream")
	}
	c.archiveSHA256 = hex.EncodeToString(sum.Sum(nil))
	c.archiveSize = counted.n
	return c, nil
}

// readFor reads the archive at path and checks that its manifest names the
// agent, version and platform it is filed under, and that its licence and
// notice are the ones agents.json pins.
func readFor(path string, a agent, version string, p platform) (contents, error) {
	f, err := os.Open(path)
	if err != nil {
		return contents{}, err
	}
	defer f.Close()
	c, err := read(f, a.files())
	if err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	if want := a.manifest(version, p); !reflect.DeepEqual(c.manifest, want) {
		return c, fmt.Errorf("%s: manifest is %+v, want %+v", path, c.manifest, want)
	}
	if got := c.sha256[licenseName]; got != a.License.SHA256 {
		return c, fmt.Errorf("%s: LICENSE hash mismatch: archive holds %s, agents.json pins %s", path, got, a.License.SHA256)
	}
	if got := c.sha256[noticeName]; a.Notice.pinned() && got != a.Notice.SHA256 {
		return c, fmt.Errorf("%s: NOTICE hash mismatch: archive holds %s, agents.json pins %s", path, got, a.Notice.SHA256)
	}
	return c, nil
}

type counter struct {
	w io.Writer
	n int64
}

func (c *counter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
