package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const usage = `usage:
  archives pack  -image NAME -version V -arch ARCH -binary FILE -license FILE [-notice FILE] -dir DIR
  archives check -image NAME -version V -arch ARCH -binary FILE -dir DIR
  archives index -image NAME -version V -base-url URL -dir DIR

pack writes DIR's archive for one platform. check re-hashes the binary in that
archive and compares it with FILE. index prints the index of all platforms.`

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	image := fs.String("image", "", "directory name under images/")
	version := fs.String("version", "", "agent version")
	arch := fs.String("arch", "", "GOARCH of the binary")
	binary := fs.String("binary", "", "the agent binary, taken from the image")
	license := fs.String("license", "", "upstream's LICENSE")
	notice := fs.String("notice", "", "upstream's NOTICE, for an agent that has one")
	dir := fs.String("dir", "", "directory holding the archives")
	baseURL := fs.String("base-url", "", "URL the mirror is served at")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if !versionPattern.MatchString(*version) {
		return fmt.Errorf("version %q is not a release version", *version)
	}
	a, err := lookupAgent(*image)
	if err != nil {
		return err
	}
	p := platform{"linux", *arch}
	archive := filepath.Join(*dir, stem(*image, *version, p)+".tar.gz")

	switch args[0] {
	case "pack":
		return packFile(archive, a, *version, p, *binary, *license, *notice)
	case "check":
		c, err := readFor(archive, a, *version, p)
		if err != nil {
			return err
		}
		want, err := hashFile(*binary)
		if err != nil {
			return err
		}
		if c.sha256[a.executable()] != want {
			return fmt.Errorf("binary hash mismatch: archive holds %s, image holds %s", c.sha256[a.executable()], want)
		}
		fmt.Fprintf(stdout, "%s: binary %s matches the image\n", filepath.Base(archive), want)
		return nil
	case "index":
		if *baseURL == "" {
			return errors.New("index needs -base-url")
		}
		ix, err := buildIndex(*image, *version, *dir, *baseURL)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(ix)
	}
	return errors.New(usage)
}

func packFile(dest string, a agent, version string, p platform, binary, license, notice string) error {
	legal := []entry{}
	lic, err := readPinned("LICENSE", license, a.License)
	if err != nil {
		return err
	}
	legal = append(legal, entryOf(lic))
	if a.Notice.pinned() {
		n, err := readPinned("NOTICE", notice, a.Notice)
		if err != nil {
			return err
		}
		legal = append(legal, entryOf(n))
	} else if notice != "" {
		return fmt.Errorf("unexpected NOTICE: agents.json says %s has none", a.AgentType)
	}
	in, err := os.Open(binary)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := checkMachine(in, p.Arch); err != nil {
		return err
	}
	st, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	err = pack(out, a.manifest(version, p), append([]entry{{st.Size(), in}}, legal...)...)
	return errors.Join(err, out.Close())
}

func readPinned(name, path string, d document) ([]byte, error) {
	if path == "" {
		return nil, fmt.Errorf("missing %s: agents.json pins one", name)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("missing %s: %w", name, err)
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != d.SHA256 {
		return nil, fmt.Errorf("%s hash mismatch: %s is %x, agents.json pins %s", name, path, sum, d.SHA256)
	}
	return b, nil
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
