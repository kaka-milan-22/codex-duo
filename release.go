package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// One explicit packaging profile. Never derive local paths from user input.
const (
	notesName   = "RELEASE_NOTES_" + version + ".md"
	archiveName = "codex-duo-" + version + "-darwin-arm64.tar.gz"
	archivePath = "dist/" + version + "/" + archiveName
	sumsPath    = "dist/" + version + "/SHA256SUMS"
)

var validRepo = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]*/[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
var githubOrigin = regexp.MustCompile(`^(?:git@github\.com:|https://github\.com/)([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)$`)

func (p *deliveryPlan) githubTarget() (string, error) {
	if p.Remote == "" || originDigest() != p.Remote {
		return "", errors.New("origin missing or changed")
	}
	url, err := gitInfo("remote", "get-url", "--push", "origin")
	match := githubOrigin.FindStringSubmatch(url)
	if err != nil || match == nil {
		return "", errors.New("unsupported github.com origin")
	}
	repo := strings.TrimSuffix(match[1], ".git")
	if !validRepo.MatchString(repo) || p.Repo != "" && repo != p.Repo {
		return "", errors.New("unexpected github.com repository")
	}
	return repo, nil
}

func readInput(path string, limit int64) ([]byte, fileStamp, error) {
	var stamp fileStamp
	for parent := filepath.Dir(path); parent != "."; parent = filepath.Dir(parent) {
		info, err := os.Lstat(parent)
		if err != nil || !info.IsDir() {
			return nil, stamp, errors.New("invalid release directory")
		}
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit {
		return nil, stamp, fmt.Errorf("invalid release input %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, stamp, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) || actual.Mode() != info.Mode() {
		return nil, stamp, errors.New("release input changed during open")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, stamp, errors.New("release input changed during read")
	}
	return data, fileStamp{Mode: info.Mode(), Hash: sha256.Sum256(data)}, nil
}

func releaseInputs(p *deliveryPlan, m *manifest) (map[string][]byte, error) {
	if p.Tag != version || !validRepo.MatchString(p.Repo) {
		return nil, errors.New("invalid release profile")
	}
	inputs := map[string][]byte{}
	for _, path := range []string{notesName, archivePath, sumsPath, "LICENSE", "THIRD_PARTY_NOTICES.txt"} {
		limit := int64(maxDiff)
		if path == archivePath {
			limit = 64 << 20
		}
		b, stamp, err := readInput(path, limit)
		if err != nil {
			return nil, err
		}
		inputs[path] = b
		m.Assets = append(m.Assets, entry(path, stamp))
	}
	want := fmt.Sprintf("%x  %s\n", sha256.Sum256(inputs[archivePath]), archiveName)
	if string(inputs[sumsPath]) != want {
		return nil, errors.New("invalid archive checksum or filename")
	}
	if !bytes.HasPrefix(inputs[notesName], []byte("# Codex Duo "+version+"\n")) ||
		!bytes.Contains(inputs[notesName], []byte(strings.Fields(want)[0])) {
		return nil, errors.New("release notes do not match tag and archive")
	}
	if err := checkArchive(inputs); err != nil {
		return nil, err
	}
	return inputs, nil
}

func checkArchive(inputs map[string][]byte) error {
	raw := bytes.NewReader(inputs[archivePath])
	z, err := gzip.NewReader(raw)
	if err != nil {
		return err
	}
	defer z.Close()
	z.Multistream(false)
	stream := &io.LimitedReader{R: z, N: 128 << 20}
	tr := tar.NewReader(stream)
	want := map[string]int64{"codex-duo": 0755, "LICENSE": 0644, "THIRD_PARTY_NOTICES.txt": 0644}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		mode, ok := want[h.Name]
		if !ok || h.Mode != mode || h.Typeflag != tar.TypeReg || h.Linkname != "" || h.Size <= 0 || h.Size > 64<<20 {
			return errors.New("unexpected release archive member")
		}
		delete(want, h.Name)
		b, err := io.ReadAll(tr)
		if err != nil {
			return err
		}
		if h.Name == "codex-duo" {
			// Little-endian MH_MAGIC_64, CPU_TYPE_ARM64 and MH_EXECUTE.
			if len(b) < 32 || !bytes.Equal(b[:8], []byte{0xcf, 0xfa, 0xed, 0xfe, 0x0c, 0, 0, 1}) ||
				!bytes.Equal(b[12:16], []byte{2, 0, 0, 0}) ||
				!bytes.Contains(inputs[notesName], []byte(fmt.Sprintf("%x", sha256.Sum256(b)))) {
				return errors.New("unexpected ARM64 executable or notes fingerprint")
			}
		} else if !bytes.Equal(b, inputs[h.Name]) {
			return errors.New("archive license or notices changed")
		}
	}
	rest, err := io.ReadAll(io.LimitReader(stream, 10241))
	if err != nil || len(want) > 0 || stream.N == 0 || len(rest) > 10240 || len(bytes.Trim(rest, "\x00")) != 0 || raw.Len() != 0 {
		return errors.New("incomplete archive or trailing data")
	}
	return nil
}

func (c *checkpoint) releaseCommand(repo, oid string) ([]string, error) {
	p := c.Task.Delivery
	cmd := []string{"gh", "release", "create", p.Tag, "--repo", "github.com/" + repo, "--verify-tag", "--target", oid}
	if p.Repo == "" {
		return append(cmd, "--generate-notes"), nil
	}
	m, inputs, err := p.makeManifest(c.Task.Snapshot, c.Approved)
	if err != nil || p.Repo != repo || m.digest() != p.Manifest || c.ReviewedManifest != p.Manifest {
		return nil, errors.New("release inputs differ from approved manifest")
	}
	// Publish private copies of the verified bytes. Never pass a mutable
	// worktree path or a glob to gh, even after a successful hash check.
	dir, err := os.MkdirTemp("/tmp", "codex-duo-release-")
	if err != nil {
		return nil, err
	}
	for _, path := range []string{notesName, archivePath, sumsPath} {
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(path)), inputs[path], 0600); err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
	}
	return append(cmd, "--notes-file", filepath.Join(dir, notesName), filepath.Join(dir, archiveName), filepath.Join(dir, "SHA256SUMS")), nil
}

// All remote reads are command/exec steps of the authorized Master. Missing,
// truncated or malformed output must not be interpreted as absence.
func remoteProbe(phase, repo string, p *deliveryPlan) []string {
	gh := []string{"gh", "api", "--hostname", "github.com"}
	switch phase {
	case "check-repo":
		return append(gh, "repos/"+repo)
	case "check-releases", "verify-releases":
		return append(gh, "--paginate", "--slurp", "repos/"+repo+"/releases?per_page=100")
	}
	// The explicit HTTPS target avoids substituting the fetch URL of origin.
	return []string{"git", "ls-remote", "--refs", "https://github.com/" + repo + ".git", p.Branch, "refs/tags/" + p.Tag}
}

func checkProbe(phase string, p *deliveryPlan, oid, output string) error {
	repo, err := p.githubTarget()
	if err != nil {
		return err
	}
	switch phase {
	case "check-repo":
		var info struct {
			Name        string `json:"full_name"`
			Permissions struct{ Push bool }
		}
		if json.Unmarshal([]byte(output), &info) != nil || info.Name != repo || !info.Permissions.Push {
			return errors.New("cannot confirm exact repository and push access")
		}
	case "check-releases", "verify-releases":
		var pages [][]struct {
			Tag string `json:"tag_name"`
		}
		if json.Unmarshal([]byte(output), &pages) != nil || len(pages) == 0 {
			return errors.New("cannot verify releases")
		}
		for _, page := range pages {
			if page == nil {
				return errors.New("invalid release page")
			}
			for _, release := range page {
				if release.Tag == "" || release.Tag == p.Tag {
					return errors.New("release already exists or response incomplete")
				}
			}
		}
	case "check-refs", "check-tag", "verify-refs":
		refs := map[string]string{}
		tag := "refs/tags/" + p.Tag
		for _, line := range strings.Split(strings.TrimSuffix(output, "\n"), "\n") {
			if line == "" && output == "" {
				continue
			}
			hash, ref, ok := strings.Cut(line, "\t")
			if !ok || ref != tag && ref != p.Branch || refs[ref] != "" || !regexp.MustCompile(`^([a-f0-9]{40}|[a-f0-9]{64})$`).MatchString(hash) {
				return errors.New("invalid remote ref response")
			}
			refs[ref] = hash
		}
		if phase != "verify-refs" && refs[tag] != "" {
			return errors.New("remote tag already exists")
		}
		if phase == "check-refs" {
			if p.Initial && refs[p.Branch] != "" {
				return errors.New("initial remote branch already exists")
			}
		} else if oid == "" || refs[p.Branch] != oid || phase == "verify-refs" && refs[tag] != oid {
			return errors.New("remote refs differ from approved commit")
		}
	default:
		return errors.New("unknown remote probe")
	}
	return nil
}
