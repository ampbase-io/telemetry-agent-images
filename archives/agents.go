// Command archives packs an agent binary into the archive the supervisor
// installs, checks one against the binary it was cut from, and writes the
// index a console reads. README.md, "Agent archives", has the layout.
package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
)

// agentsJSON names the images an archive is cut from. Fluent Bit is absent
// because its binary does not run without the libraries in its image. The
// table is not under images/, where a new file would change an image's tree
// hash and republish it.
//
//go:embed agents.json
var agentsJSON []byte

type agent struct {
	// AgentType is the supervisor's agent.type for this agent.
	AgentType string `json:"agent_type"`
	// BinaryPath is where the image keeps the binary. Its base name is the
	// executable's name in the archive.
	BinaryPath string `json:"binary_path"`
	// Probe is what the supervisor's adapter runs to list the binary's
	// components. Empty for an agent type with none to list (Refinery).
	Probe       []string `json:"probe"`
	ProbeFormat string   `json:"probe_format"`
}

func (a agent) executable() string { return path.Base(a.BinaryPath) }

func lookupAgent(image string) (agent, error) {
	var agents map[string]agent
	if err := json.Unmarshal(agentsJSON, &agents); err != nil {
		return agent{}, fmt.Errorf("agents.json: %w", err)
	}
	a, ok := agents[image]
	if !ok {
		return agent{}, fmt.Errorf("no archive is cut from image %q", image)
	}
	return a, nil
}

// platforms is every platform a build is published for, as GOOS/GOARCH.
var platforms = []platform{{"linux", "amd64"}, {"linux", "arm64"}}

type platform struct{ OS, Arch string }

// The version becomes part of file names and URLs.
var versionPattern = regexp.MustCompile(`^v?[0-9]+(\.[0-9]+)*$`)

func stem(image, version string, p platform) string {
	return fmt.Sprintf("%s_%s_%s_%s", image, version, p.OS, p.Arch)
}
