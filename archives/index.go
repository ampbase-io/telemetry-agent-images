package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// index is the published record of one agent release. It holds no time and no
// run id: the same binaries give the same index, which is how the workflow
// sees that a release is already on the mirror.
type index struct {
	SchemaVersion int             `json:"schema_version"`
	BuildID       string          `json:"build_id"`
	Agent         string          `json:"agent"`
	AgentType     string          `json:"agent_type"`
	Version       string          `json:"version"`
	Platforms     []indexPlatform `json:"platforms"`
}

type indexPlatform struct {
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	BinarySHA256  string `json:"binary_sha256"`
	ArchiveSHA256 string `json:"archive_sha256"`
	ArchiveSize   int64  `json:"archive_size"`
	ArchiveURL    string `json:"archive_url"`
	BundleURL     string `json:"bundle_url"`
	// ComponentsURL is null for an agent type with no probe: its components
	// are not known, which is not the same as having none.
	ComponentsURL *string `json:"components_url"`
}

// buildID is the SHA-256 of one "{os}/{arch} {binary sha256}\n" line per
// platform, the lines sorted by byte.
func buildID(ps []indexPlatform) string {
	lines := make([]string, 0, len(ps))
	for _, p := range ps {
		lines = append(lines, fmt.Sprintf("%s/%s %s\n", p.OS, p.Arch, p.BinarySHA256))
	}
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "")))
	return hex.EncodeToString(sum[:])
}

// buildIndex reads every platform's archive and component list from dir.
func buildIndex(image, version, dir, baseURL string) (index, error) {
	a, err := lookupAgent(image)
	if err != nil {
		return index{}, err
	}
	ix := index{SchemaVersion: 1, Agent: image, AgentType: a.AgentType, Version: version}
	for _, p := range platforms {
		name := stem(image, version, p)
		c, err := readFor(filepath.Join(dir, name+".tar.gz"), a, version, p)
		if err != nil {
			return index{}, err
		}
		at := fmt.Sprintf("%s/agents/sha256/%s/%s", baseURL, c.archiveSHA256, name)
		entry := indexPlatform{
			OS: p.OS, Arch: p.Arch,
			BinarySHA256:  c.binarySHA256,
			ArchiveSHA256: c.archiveSHA256,
			ArchiveSize:   c.archiveSize,
			ArchiveURL:    at + ".tar.gz",
			BundleURL:     at + ".tar.gz.sigstore.json",
		}
		if len(a.Probe) > 0 {
			ext := ".components." + a.ProbeFormat
			if err := checkList(filepath.Join(dir, name+ext), a.ProbeFormat); err != nil {
				return index{}, err
			}
			url := at + ext
			entry.ComponentsURL = &url
		}
		ix.Platforms = append(ix.Platforms, entry)
	}
	ix.BuildID = buildID(ix.Platforms)
	return ix, nil
}

// checkList refuses a list that names no source or receiver. Published, it
// would read as a build that can run nothing.
func checkList(path, format string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	ok := false
	switch format {
	case "yaml": // otelcol components
		ok = bytes.Contains(b, []byte("\nreceivers:\n    - name: "))
	case "json": // vector list --format json
		var l struct{ Sources []string }
		ok = json.Unmarshal(b, &l) == nil && len(l.Sources) > 0
	}
	if !ok {
		return fmt.Errorf("%s: not a component list in the shape the supervisor parses", path)
	}
	return nil
}
