package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBuildIDVector(t *testing.T) {
	// The README gives this vector for other implementations. By hand:
	//   printf 'linux/amd64 %064d\nlinux/arm64 %064d\n' 1 2 | sha256sum
	const want = "86ffbc7b2ca88ca7f1f24fa70bd43535bd54bc45a1d0d0f5941b08db3c0ed731"
	amd := indexPlatform{OS: "linux", Arch: "amd64", BinarySHA256: fmt.Sprintf("%064d", 1)}
	arm := indexPlatform{OS: "linux", Arch: "arm64", BinarySHA256: fmt.Sprintf("%064d", 2)}
	if got := buildID([]indexPlatform{amd, arm}); got != want {
		t.Errorf("build id = %s, want %s", got, want)
	}
	if got := buildID([]indexPlatform{arm, amd}); got != want {
		t.Errorf("build id depends on the order of its platforms: %s", got)
	}
	arm.BinarySHA256 = fmt.Sprintf("%064d", 3)
	if got := buildID([]indexPlatform{amd, arm}); got == want {
		t.Error("build id did not change with a binary")
	}
}

var testFiles = []string{"otelcol", licenseName, noticeName}

var testManifest = manifest{AgentType: "otelcol", Version: "1.2.3", OS: "linux", Arch: "amd64", Files: testFiles}

// testBinary compresses about as a binary does, partly, so that the golden
// hash depends on the compressor's choices.
func testBinary() []byte {
	var b bytes.Buffer
	for i := range 20000 {
		s := sha256.Sum256([]byte{byte(i), byte(i >> 8)})
		fmt.Fprintf(&b, "symbol.%d\x00%s", i%97, s[:i%24])
	}
	return b.Bytes()
}

func packBytes(t *testing.T, binary []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := pack(&out, testManifest, entryOf(binary), entryOf(testLicense), entryOf(testNotice)); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// An archive's key on the mirror is its hash. A Go release that compresses
// differently gives every agent a new archive for the same binary, which is
// allowed and never silent: update the hash in the change that moves Go.
// Go 1.27.5 already differs from the 1.26.0 that go.mod names; to run this
// with a newer Go installed, set GOTOOLCHAIN=go1.26.0.
func TestPackGolden(t *testing.T) {
	const want = "82afab181b8b5bc89e93348141557e623a504766f1a85a8c82cbca6a4f4e315f"
	sum := sha256.Sum256(packBytes(t, testBinary()))
	if got := hex.EncodeToString(sum[:]); got != want {
		t.Errorf("archive = %s, want %s", got, want)
	}
}

func TestReadRoundTrip(t *testing.T) {
	binary := testBinary()
	archive := packBytes(t, binary)
	c, err := read(bytes.NewReader(archive), testFiles)
	if err != nil {
		t.Fatal(err)
	}
	want := contents{sum(archive), int64(len(archive)), map[string]string{
		"otelcol": sum(binary), licenseName: sum(testLicense), noticeName: sum(testNotice)}, testManifest}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("read = %+v, want %+v", c, want)
	}
}

func TestReadRefuses(t *testing.T) {
	good := packBytes(t, testBinary())
	flipped := bytes.Clone(good)
	flipped[len(flipped)/2] ^= 1
	// An archive of these entries, whose manifest lists testFiles whatever it
	// holds.
	tarOf := func(names ...string) []byte {
		head, err := testManifest.encode()
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		gz := gzip.NewWriter(&b)
		tw := tar.NewWriter(gz)
		for _, n := range names {
			_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: n, Size: int64(len(head)), ModTime: time.Unix(0, 0)})
			_, _ = tw.Write(head)
		}
		_, _ = tw.Close(), gz.Close()
		return b.Bytes()
	}
	gunzip := func(b []byte) []byte {
		gz, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		out, err := io.ReadAll(gz)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	rezip := func(b []byte) []byte {
		var out bytes.Buffer
		gz := gzip.NewWriter(&out)
		_, _ = gz.Write(b)
		_ = gz.Close()
		return out.Bytes()
	}
	plain := gunzip(good)
	hidden := gunzip(tarOf(licenseName))
	end := len(plain) - 1024 // the end marker's two blocks
	const notOurs = "not, byte for byte, what this tool writes"
	// insert puts b between the last entry and the end marker.
	insert := func(b []byte) []byte {
		return rezip(slices.Concat(plain[:end], b, plain[end:]))
	}
	// metadata is the record a tar writer emits ahead of an entry whose name
	// needs it, without the entry.
	metadata := func(f tar.Format) []byte {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: strings.Repeat("n", 300), Format: f}); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()[:b.Len()-512]
	}
	// An otherwise good archive around another manifest entry.
	withManifest := func(head []byte) []byte {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		for i, body := range [][]byte{head, testBinary(), testLicense, testNotice} {
			if err := writeEntry(tw, i, append([]string{manifestName}, testFiles...)[i], entryOf(body)); err != nil {
				t.Fatal(err)
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		return rezip(b.Bytes())
	}
	head, err := testManifest.encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := read(bytes.NewReader(withManifest(head)), testFiles); err != nil {
		t.Errorf("the unaltered manifest: %v", err)
	}
	var commented bytes.Buffer
	cw := gzip.NewWriter(&commented)
	cw.Comment = "hello"
	_, _ = cw.Write(plain)
	_ = cw.Close()
	for name, tc := range map[string]struct {
		archive []byte
		want    string
	}{
		"a tar after the end":         {rezip(append(bytes.Clone(plain), hidden...)), notOurs},
		"extra zero padding":          {rezip(append(bytes.Clone(plain), make([]byte, 512)...)), notOurs},
		"a PAX record at the end":     {insert(metadata(tar.FormatPAX)), notOurs},
		"a GNU long name at the end":  {insert(metadata(tar.FormatGNU)), notOurs},
		"text after the manifest":     {withManifest(append(bytes.Clone(head), "not JSON"...)), notOurs},
		"far more after the manifest": {withManifest(append(bytes.Clone(head), make([]byte, 1<<17)...)), notOurs},
		"an unknown field":            {withManifest(bytes.Replace(head, []byte(`{`), []byte(`{"x":1,`), 1)), notOurs},
		"another mode":                {tarOf(manifestName, "otelcol", licenseName, noticeName), notOurs},
		"a gzip comment":              {commented.Bytes(), "gzip header carries data"},
		"a second gzip member":        {append(bytes.Clone(good), rezip(hidden)...), "data after its gzip stream"},
		"bytes after the gzip":        {append(bytes.Clone(good), 0), "data after its gzip stream"},
		"one byte flipped":            {flipped, "archive is damaged"},
		"truncated":                   {good[:len(good)-4], "archive is damaged"},
		"another executable":          {tarOf(manifestName, "vector"), `"vector", want the file "otelcol"`},
		"no licence":                  {tarOf(manifestName, "otelcol", noticeName), `"NOTICE", want the file "LICENSE"`},
		"no notice":                   {tarOf(manifestName, "otelcol", licenseName), "entry 3: EOF"},
		"notice first":                {tarOf(manifestName, "otelcol", noticeName, licenseName), `"NOTICE", want the file "LICENSE"`},
		"a fifth entry":               {tarOf(manifestName, "otelcol", licenseName, noticeName, "extra"), `extra entry "extra"`},
		"no manifest in front":        {tarOf("otelcol", manifestName), `want the file "manifest.json"`},
	} {
		if _, err := read(bytes.NewReader(tc.archive), testFiles); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

// The test binary is itself an ELF file for this machine, so it stands in
// for an agent of this architecture.
func TestPackRefusesAnotherArchitecture(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pinTestDocuments(t)
	license, notice := filepath.Join(dir, licenseName), filepath.Join(dir, noticeName)
	for path, body := range map[string][]byte{license: testLicense, notice: testNotice} {
		if err := os.WriteFile(path, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	packed := 0
	for _, p := range platforms {
		err := run([]string{"pack", "-image", "vector", "-version", "1.2.3", "-arch", p.Arch, "-binary", self, "-license", license, "-notice", notice, "-dir", dir}, io.Discard)
		if err == nil {
			packed++
		} else if !strings.Contains(err.Error(), "binary is for EM_") {
			t.Errorf("%s: %v", p.Arch, err)
		}
	}
	if packed != 1 {
		t.Errorf("packed for %d architectures, want 1", packed)
	}
}

func writeRelease(t *testing.T, dir, image string) {
	t.Helper()
	pinTestDocuments(t)
	a, err := lookupAgent(image)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range platforms {
		var b bytes.Buffer
		if err := pack(&b, a.manifest("1.2.3", p), entryOf([]byte(p.Arch)), entryOf(testLicense), entryOf(testNotice)); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, stem(image, "1.2.3", p)+".tar.gz"), b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIndex(t *testing.T) {
	dir := t.TempDir()
	writeRelease(t, dir, "refinery")
	ix, err := buildIndex("refinery", "1.2.3", dir, "https://example.test")
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range ix.Platforms {
		if p.Components != (components{Status: "not_applicable"}) {
			t.Errorf("refinery has no components to list, but its index says %+v", p.Components)
		}
		sum := sha256.Sum256([]byte(platforms[i].Arch))
		if p.BinarySHA256 != hex.EncodeToString(sum[:]) {
			t.Errorf("%s: binary hash is not of the packed bytes", p.Arch)
		}
		want := fmt.Sprintf("https://example.test/agents/sha256/%s/refinery_1.2.3_linux_%s.tar.gz", p.ArchiveSHA256, p.Arch)
		if p.ArchiveURL != want || p.BundleURL != want+".sigstore.json" {
			t.Errorf("urls = %s, %s; want %s", p.ArchiveURL, p.BundleURL, want)
		}
	}

	// A platform's archive filed under the other's name.
	from := filepath.Join(dir, "refinery_1.2.3_linux_amd64.tar.gz")
	to := filepath.Join(dir, "refinery_1.2.3_linux_arm64.tar.gz")
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
	if _, err := buildIndex("refinery", "1.2.3", dir, "x"); err == nil || !strings.Contains(err.Error(), "no such file") {
		t.Errorf("missing platform: err = %v", err)
	}
	if _, err := readFor(to, agent{AgentType: "refinery", BinaryPath: "/refinery", Notice: document{"r", sum(testNotice)}}, "1.2.3", platforms[1]); err == nil || !strings.Contains(err.Error(), "manifest is") {
		t.Errorf("swapped platform: err = %v", err)
	}
}

func TestAgentsSayWhetherTheyListComponents(t *testing.T) {
	for _, image := range []string{"otelcol-contrib", "refinery", "vector"} {
		if _, err := lookupAgent(image); err != nil {
			t.Error(err)
		}
	}
	license := `"license":{"repo":"r","sha256":"` + strings.Repeat("0", 64) + `"},"notice":{"repo":"r","sha256":"none"}`
	for body, ok := range map[string]bool{
		``:                                     false,
		`,"components":"listed"`:               false,
		`,"components":"unknown"`:              false,
		`,"components":"not_applicable"`:       true,
		`,"probe":["x"],"probe_format":"json"`: false,
		`,"components":"listed","probe":["x"]`: false,
		`,"components":"listed","probe":["x"],"probe_format":"json"`:         true,
		`,"components":"not_applicable","probe":["x"],"probe_format":"json"`: false,
	} {
		if _, err := lookupAgentIn([]byte(`{"a":{`+license+body+`}}`), "a"); (err == nil) != ok {
			t.Errorf("%s: err = %v", body, err)
		}
	}
	pin := strings.Repeat("0", 64)
	for body, ok := range map[string]bool{
		`"license":{"repo":"r","sha256":"PIN"},"notice":{"repo":"r","sha256":"PIN"}`:  true,
		`"license":{"repo":"r","sha256":"PIN"},"notice":{"repo":"r","sha256":"none"}`: true,
		`"license":{"repo":"r","sha256":"PIN"}`:                                       false,
		`"license":{"repo":"r","sha256":"PIN"},"notice":{"repo":"r"}`:                 false,
		`"license":{"repo":"r","sha256":"none"},"notice":{"repo":"r","sha256":"PIN"}`: false,
		`"notice":{"repo":"r","sha256":"PIN"}`:                                        false,
	} {
		table := `{"a":{"components":"not_applicable",` + strings.ReplaceAll(body, "PIN", pin) + `}}`
		if _, err := lookupAgentIn([]byte(table), "a"); (err == nil) != ok {
			t.Errorf("%s: err = %v", body, err)
		}
	}
}

func TestIndexNeedsAWholeComponentList(t *testing.T) {
	dir := t.TempDir()
	writeRelease(t, dir, "vector")
	if _, err := buildIndex("vector", "1.2.3", dir, "x"); err == nil || !strings.Contains(err.Error(), "no such file") {
		t.Errorf("no list: err = %v", err)
	}
	seen := map[string]bool{}
	for body, ok := range map[string]bool{`{"sources":["file"]}`: true, `{"sources":["file","exec"]}`: true, `{"sources":[]}`: false, ``: false} {
		for _, p := range platforms {
			if err := os.WriteFile(filepath.Join(dir, stem("vector", "1.2.3", p)+".components.json"), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		ix, err := buildIndex("vector", "1.2.3", dir, "x")
		if (err == nil) != ok {
			t.Errorf("list %q: err = %v", body, err)
		}
		if !ok {
			continue
		}
		// Another list for the same binary is another index and another key.
		sum := sha256.Sum256([]byte(body))
		got, sha := ix.Platforms[0].Components, hex.EncodeToString(sum[:])
		want := components{"listed", "x/agents/sha256/" + sha + "/vector_1.2.3_linux_amd64.components.json", sha}
		if got != want || seen[got.URL] {
			t.Errorf("list %q: components = %+v, want %+v, not seen before", body, got, want)
		}
		seen[got.URL] = true
	}
}
