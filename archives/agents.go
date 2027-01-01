// Command archives packs an agent binary into the archive the supervisor
// installs, checks one against the binary it was cut from, and writes the
// index a console reads. README.md, "Agent archives", has the layout.
package main

import (
	_ "embed"
	"encoding/hex"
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
	// License and Notice are upstream's files of those names. Every agent
	// has a licence; Notice says none where upstream publishes no notice.
	License document `json:"license"`
	Notice  document `json:"notice"`
	// Components is the index's components.status: listed, or not_applicable
	// for an agent type with no build-time components. It is written out, not
	// inferred from a missing probe, so that an agent added without one fails.
	Components string `json:"components"`
	// Probe is what the supervisor's adapter runs to list them.
	Probe       []string `json:"probe"`
	ProbeFormat string   `json:"probe_format"`
}

// document is a file in an upstream GitHub repository at a version's tag.
// None of the images carries its agent's own, so scripts/fetch-legal takes
// them from there. SHA256 pins the file, so one that changes upstream fails
// the cut until someone has read it. noDocument says upstream has none, and
// one that appears fails the cut too.
type document struct {
	Repo   string `json:"repo"`
	SHA256 string `json:"sha256"`
}

const noDocument = "none"

func (d document) pinned() bool {
	_, err := hex.DecodeString(d.SHA256)
	return d.Repo != "" && len(d.SHA256) == 64 && err == nil
}

// files names every entry of the agent's archive after the manifest, in order.
func (a agent) files() []string {
	f := []string{a.executable(), licenseName}
	if a.Notice.pinned() {
		f = append(f, noticeName)
	}
	return f
}

func (a agent) executable() string { return path.Base(a.BinaryPath) }

func (a agent) validate() error {
	if !a.License.pinned() {
		return fmt.Errorf("license needs a repo and a sha256")
	}
	if !a.Notice.pinned() && (a.Notice.Repo == "" || a.Notice.SHA256 != noDocument) {
		return fmt.Errorf("notice needs a repo, and a sha256 or %q", noDocument)
	}
	hasProbe := len(a.Probe) > 0 && a.ProbeFormat != ""
	switch {
	case a.Components == componentsListed && hasProbe:
	case a.Components == componentsNotApplicable && len(a.Probe) == 0 && a.ProbeFormat == "":
	default:
		return fmt.Errorf("components is %q with probe %q (%q): want %s with both, or %s with neither",
			a.Components, a.Probe, a.ProbeFormat, componentsListed, componentsNotApplicable)
	}
	return nil
}

func lookupAgent(image string) (agent, error) { return lookupAgentIn(agentsJSON, image) }

func lookupAgentIn(table []byte, image string) (agent, error) {
	var agents map[string]agent
	if err := json.Unmarshal(table, &agents); err != nil {
		return agent{}, fmt.Errorf("agents.json: %w", err)
	}
	a, ok := agents[image]
	if !ok {
		return agent{}, fmt.Errorf("no archive is cut from image %q", image)
	}
	if err := a.validate(); err != nil {
		return agent{}, fmt.Errorf("agents.json: %s: %w", image, err)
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
