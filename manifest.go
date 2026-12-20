package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type manifestFile struct {
	Path   string `json:"path"`
	Mode   string `json:"mode"`
	SHA256 string `json:"sha256"`
}

type manifest struct {
	Identity string         `json:"public_identity_sha256"`
	Message  string         `json:"commit_message"`
	Snapshot string         `json:"snapshot"`
	Branch   string         `json:"branch"`
	Initial  bool           `json:"initial"`
	Files    []manifestFile `json:"files,omitempty"`
	Repo     string         `json:"repo,omitempty"`
	Tag      string         `json:"tag,omitempty"`
	Assets   []manifestFile `json:"release_inputs,omitempty"`
}

func (m manifest) bytes() []byte  { return append(encode(m), '\n') }
func (m manifest) digest() string { return fmt.Sprintf("%x", sha256.Sum256(m.bytes())) }

func entry(path string, stamp fileStamp) manifestFile {
	return manifestFile{path, fmt.Sprintf("%04o", stamp.Mode.Perm()), fmt.Sprintf("%x", stamp.Hash)}
}

// This opt-in profile accepts source and distribution documents only. In
// particular, generated code in captured test runs must not become source.
var reusableDriver = regexp.MustCompile(`^testdata/((acceptance|managed|live)\.sh|(check|terminal)\.py|v2\.3/(live|check)\.py|v2\.2/(check\.py|reproduce\.sh|shim/(codex\.sh|filter\.py)))$`)
var excludedSource = regexp.MustCompile(`(?i)(^|[/_.-])(dist|logs?|build|vendor|node_modules|target|bin|tmp|evidence|private|sessions?|registry|database|coverage|runs?|output|artifacts?|credentials?|secrets?|tokens?|passwords?|keys?|kubeconfig.*|terraform.tfstate.*)([/_.-]|$)|[.](db|sqlite|log|jsonl|out|test|trace|bak|tmp|tar|gz)[.]`)

func initialSource(name string) bool {
	if !allowed(name) || excludedSource.MatchString(name) || strings.Contains("/"+strings.ToLower(name), "/codex-duo-") {
		return false
	}
	switch name {
	case ".gitignore", "go.mod", "go.sum", "LICENSE", "THIRD_PARTY_NOTICES.txt", "review.schema.json":
		return true
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") || strings.EqualFold(part, "testdata") {
			return reusableDriver.MatchString(name)
		}
	}
	switch filepath.Ext(name) {
	case ".go", ".sh", ".py", ".md":
		return true
	}
	return false
}

// Run before capture so an unsupported initial file is never read merely
// because it is untracked. A non-empty index is never an initial grant.
func initialPreflight() error {
	// An orphan branch also has an unborn HEAD. It is not an empty repo.
	refs, err := gitInfo("for-each-ref", "--count=1", "--format=%(refname)")
	if err != nil || refs != "" {
		return errors.New("initial scope requires a repository without refs")
	}
	index, err := gitInfo("ls-files", "--stage", "-z")
	if err != nil || index != "" {
		return errors.New("initial scope requires an empty index")
	}
	paths, err := gitInfo("ls-files", "--others", "--exclude-standard", "-z")
	if err != nil || paths == "" {
		return errors.New("no initial candidates")
	}
	for _, name := range strings.Split(strings.TrimSuffix(paths, "\x00"), "\x00") {
		if !initialSource(name) {
			return errors.New("unsupported initial source path")
		}
	}
	return nil
}

func (p *deliveryPlan) makeManifest(id string, stamps map[string]fileStamp) (manifest, map[string][]byte, error) {
	m := manifest{Branch: p.Branch, Initial: p.Initial, Repo: p.Repo, Identity: p.Identity, Message: commitMessage}
	if p.Manifest == "" {
		m.Identity = publicIdentity()
	} else if p.Identity == "" {
		return m, nil, errors.New("public Git identity required")
	}
	if p.Initial {
		m.Snapshot = id
		for name, stamp := range stamps {
			if !initialSource(name) || !stamp.Mode.IsRegular() || stamp.Mode != stamp.Mode.Perm() {
				return m, nil, errors.New("unsupported initial candidate")
			}
			m.Files = append(m.Files, entry(name, stamp))
		}
		sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Path < m.Files[j].Path })
		if len(m.Files) == 0 {
			return m, nil, errors.New("empty initial scope")
		}
	}
	if p.Repo == "" {
		return m, nil, nil
	}
	m.Tag = p.Tag
	inputs, err := releaseInputs(p, &m)
	return m, inputs, err
}

func (p *deliveryPlan) prepareManifest(s snapshot) (manifest, error) {
	if p.Initial {
		if err := initialPreflight(); err != nil {
			return manifest{}, err
		}
		if s.Head != "unborn" || len(s.stamps) != len(s.untracked) {
			return manifest{}, errors.New("initial scope requires an unborn branch with only untracked files")
		}
	}
	branch, err := gitInfo("symbolic-ref", "HEAD")
	if err != nil || !strings.HasPrefix(branch, "refs/heads/") || branch != p.Branch {
		return manifest{}, errors.New("manifest branch changed")
	}
	m, _, err := p.makeManifest(s.ID, s.stamps)
	if err == nil && p.Manifest != "" && m.digest() != p.Manifest {
		err = errors.New("manifest changed; a new human grant and independent review are required")
	}
	return m, err
}

// Print data for inspection, never a directive. This command needs neither
// a running session nor a configured remote and cannot grant delivery.
func printManifest(args []string) error {
	f := flag.NewFlagSet("manifest", flag.ContinueOnError)
	p := &deliveryPlan{}
	f.BoolVar(&p.Initial, "initial", false, "enumerate all sources on an unborn branch with an empty index")
	f.StringVar(&p.Repo, "repo", "", "expected github.com owner/repository")
	f.StringVar(&p.Tag, "release", "", "include the reviewed Codex Duo ARM64 release inputs for this tag")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || !p.Initial && p.Repo == "" || (p.Repo != "") != (p.Tag != "") {
		return errors.New("usage: codex-duo manifest [--initial] [--release TAG --repo OWNER/REPO]")
	}
	if p.Initial {
		if err := initialPreflight(); err != nil {
			return err
		}
	}
	p.Branch, _ = gitInfo("symbolic-ref", "HEAD")
	s, err := capture()
	if err != nil {
		return err
	}
	m, err := p.prepareManifest(s)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(m.bytes())
	return err
}

func (c *checkpoint) scopedFiles() ([]string, error) {
	p := c.Task.Delivery
	if p.Manifest == "" || c.ReviewedManifest != p.Manifest || c.ReviewThread == "" || c.Task.State != "PASS" ||
		c.Task.Review == nil || c.Task.Review.Verdict != "PASS" || c.Task.Test == "" || p.Initial && c.Baseline != c.Task.Snapshot {
		return nil, errors.New("missing independent manifest review")
	}
	if p.Repo == "" && (!p.Initial || p.Release == "release") || p.Repo != "" && (!p.Push || p.Release != "release" || p.Tag != version) {
		return nil, errors.New("invalid manifest scope")
	}
	m, _, err := p.makeManifest(c.Task.Snapshot, c.Approved)
	if err != nil || m.digest() != p.Manifest {
		return nil, errors.New("reviewed manifest mismatch")
	}
	if !p.Initial {
		return nil, nil
	}
	if c.Task.Head != "unborn" || len(m.Files) != len(c.Initial) || len(m.Files) != len(c.Untracked) || len(m.Files) != len(c.Task.Dirty) {
		return nil, errors.New("incomplete initial file list")
	}
	var files []string
	for _, f := range m.Files {
		stamp := c.Approved[f.Path]
		if c.Initial[f.Path] != stamp || c.Untracked[f.Path] != stamp {
			return nil, errors.New("initial file changed")
		}
		files = append(files, f.Path)
	}
	return files, nil
}

func (a *audit) requireManifest(m manifest) string {
	a.scope = m.digest()
	a.remaining = map[string]bool{}
	var prompt bytes.Buffer
	fmt.Fprintf(&prompt, "\nRead the entire authorized manifest. Run EACH command below separately and verbatim before PASS. Inspect every file, mode and hash.\n%s", m.bytes())
	add := func(cmd string) {
		if !a.remaining[cmd] {
			a.remaining[cmd] = true
			fmt.Fprintln(&prompt, cmd)
		}
	}
	for _, file := range m.Files {
		add("cat -- " + file.Path)
	}
	if m.Repo != "" {
		add("cat -- " + notesName)
		add("cat -- " + sumsPath)
		add("shasum -a 256 -- " + notesName + " " + archivePath + " " + sumsPath)
		add("tar -tzf " + archivePath)
	}
	return prompt.String()
}
