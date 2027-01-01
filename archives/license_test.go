package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// upstreamLicense returns the licence agents.json pins. The copies under
// images/ are upstream's, the collector's but for a blank first line.
func upstreamLicense(t *testing.T, image string) []byte {
	t.Helper()
	b, err := os.ReadFile("../images/" + image + "/LICENSE." + image)
	if err != nil {
		t.Fatal(err)
	}
	if image == "otelcol-contrib" {
		b = bytes.TrimPrefix(b, []byte("\n"))
	}
	return b
}

func TestLicenceIsThePinnedOne(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, image := range []string{"otelcol-contrib", "refinery", "vector"} {
		dir := t.TempDir()
		good := upstreamLicense(t, image)
		altered := bytes.Clone(good)
		altered[len(altered)/2] ^= 1
		for name, body := range map[string][]byte{"pinned": good, "altered": altered} {
			if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for name, want := range map[string]string{
			"pinned": "", "altered": "licence hash mismatch", "missing": "no such file",
		} {
			err := run([]string{"pack", "-image", image, "-version", "1.2.3", "-arch", runtime.GOARCH,
				"-binary", self, "-license", filepath.Join(dir, name), "-dir", dir}, io.Discard)
			if (err == nil) != (want == "") || (err != nil && !strings.Contains(err.Error(), want)) {
				t.Errorf("%s, %s licence: err = %v, want %q", image, name, err, want)
			}
		}

		// An archive already cut with another licence is refused too.
		a, err := lookupAgent(image)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		m := manifest{a.AgentType, "1.2.3", "linux", "amd64"}
		if err := pack(&b, a.executable(), m, strings.NewReader("x"), 1, altered); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "a.tar.gz")
		if err := os.WriteFile(file, b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := readFor(file, a, "1.2.3", platforms[0]); err == nil || !strings.Contains(err.Error(), "licence hash mismatch") {
			t.Errorf("%s: archive with an altered licence: err = %v", image, err)
		}
	}
}
