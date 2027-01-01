package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var (
	testLicense = []byte("Do as you like.\n")
	testNotice  = []byte("Written by someone.\n")
)

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// pinTestDocuments points every agent in agents.json at the two documents
// above, for tests that build a whole release.
func pinTestDocuments(t *testing.T) {
	t.Helper()
	var agents map[string]agent
	if err := json.Unmarshal(agentsJSON, &agents); err != nil {
		t.Fatal(err)
	}
	for name, a := range agents {
		a.License.SHA256, a.Notice.SHA256 = sum(testLicense), sum(testNotice)
		agents[name] = a
	}
	b, err := json.Marshal(agents)
	if err != nil {
		t.Fatal(err)
	}
	old := agentsJSON
	agentsJSON = b
	t.Cleanup(func() { agentsJSON = old })
}

func TestPackHoldsTheLicenceAndNoticeToTheirPins(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file := func(name string, b []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	license, notice := file("license", testLicense), file("notice", testNotice)
	altered, none := file("altered", []byte("?")), filepath.Join(dir, "none")

	with := agent{AgentType: "a", BinaryPath: "/a",
		License: document{"r", sum(testLicense)}, Notice: document{"r", sum(testNotice)}}
	without := with
	without.Notice.SHA256 = noDocument

	p := platform{"linux", runtime.GOARCH}
	for name, tc := range map[string]struct {
		hasNotice       bool
		license, notice string
		want            string
	}{
		"both":               {true, license, notice, ""},
		"no licence":         {true, none, notice, "missing LICENSE"},
		"altered licence":    {true, altered, notice, "LICENSE hash mismatch"},
		"no notice":          {true, license, "", "missing NOTICE"},
		"notice not fetched": {true, license, none, "missing NOTICE"},
		"altered notice":     {true, license, altered, "NOTICE hash mismatch"},
		"has none":           {false, license, "", ""},
		"unexpected notice":  {false, license, notice, "unexpected NOTICE"},
	} {
		dest := filepath.Join(dir, "a.tar.gz")
		a, other := with, without
		if !tc.hasNotice {
			a, other = without, with
		}
		err := packFile(dest, a, "1.2.3", p, self, tc.license, tc.notice)
		if tc.want != "" {
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: err = %v, want %q", name, err, tc.want)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if _, err := readFor(dest, a, "1.2.3", p); err != nil {
			t.Errorf("%s: reading it back: %v", name, err)
		}
		// The same archive, read as the agent with the other set of files.
		if _, err := readFor(dest, other, "1.2.3", p); err == nil || !strings.Contains(err.Error(), "manifest lists") {
			t.Errorf("%s: read as an agent with other files: err = %v", name, err)
		}
	}
}

// An archive can be well formed and still hold another document.
func TestReadForRefusesAnotherDocument(t *testing.T) {
	a := agent{AgentType: "a", BinaryPath: "/a",
		License: document{"r", sum(testLicense)}, Notice: document{"r", sum(testNotice)}}
	for name, tc := range map[string]struct {
		license, notice []byte
		want            string
	}{
		"licence": {testNotice, testNotice, "LICENSE hash mismatch"},
		"notice":  {testLicense, testLicense, "NOTICE hash mismatch"},
	} {
		var b bytes.Buffer
		if err := pack(&b, a.manifest("1.2.3", platforms[0]), entryOf([]byte("x")), entryOf(tc.license), entryOf(tc.notice)); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "a.tar.gz")
		if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := readFor(path, a, "1.2.3", platforms[0]); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}
