package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func assetFixture(t *testing.T) {
	t.Helper()
	writeFile(t, "LICENSE", "MIT fixture")
	writeFile(t, "THIRD_PARTY_NOTICES.txt", "notices")
	writeFile(t, ".gitignore", "/dist/\n")
	if err := os.MkdirAll("dist/"+version, 0700); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	w := tar.NewWriter(gz)
	bin := make([]byte, 64)
	copy(bin, []byte{0xcf, 0xfa, 0xed, 0xfe, 12, 0, 0, 1})
	bin[12] = 2
	for _, name := range []string{"codex-duo", "LICENSE", "THIRD_PARTY_NOTICES.txt"} {
		data, mode := bin, int64(0755)
		if name != "codex-duo" {
			var err error
			data, err = os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			mode = 0644
		}
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if w.Close() != nil || gz.Close() != nil {
		t.Fatal("archive")
	}
	writeFile(t, archivePath, buf.String())
	hash := sha256.Sum256(buf.Bytes())
	writeFile(t, sumsPath, fmt.Sprintf("%x  %s\n", hash, archiveName))
	writeFile(t, notesName, fmt.Sprintf("# Codex Duo %s\n%X\n%x\n%x", version, hash, hash, sha256.Sum256(bin)))
}

const testMail = "123+DuoTest" + "@users.noreply.github.com"

func publicFixture(t *testing.T) {
	tempRepo(t)
	gitCmd(t, "config", "user.name", "DuoTest")
	gitCmd(t, "config", "user.email", testMail)
}

func initialReview(t *testing.T, release bool) *harness {
	t.Helper()
	publicFixture(t)
	a, b := deliveryPair(t)
	writeFile(t, "main.go", "package main\n")
	p := authorize("交付：commit")
	p.Initial = true
	prefix, grant := "首发清单：", "交付：commit"
	if release {
		assetFixture(t)
		gitCmd(t, "remote", "add", "origin", "https://github.com/demo/fixture.git")
		p.Repo, p.Tag = "demo/fixture", version
		prefix, grant = "首发发布清单：demo/fixture ", "交付：commit push tag "+version+" release"
	}
	m, err := p.prepareManifest(snap(t))
	if err != nil {
		t.Fatal(err)
	}
	a.begin()
	a.user = "@B verify\n" + prefix + m.digest() + "\n" + grant
	msg := a.tool("task_assign", assignment{Target: "B", Objective: "verify", Criteria: "check", Instructions: "review", Test: "sh test.sh"})
	if a.current == nil || a.current.Delivery == nil || !a.current.Delivery.Initial {
		t.Fatal(msg)
	}
	a.completed("completed")
	autoAttempt(t, a, b)
	relay(b, a)
	a.startAuto("review")
	zero := 0
	observe := func(command string) {
		a.audit.record(reviewItem{Type: "commandExecution", Command: command, ExitCode: &zero, Status: "completed"})
	}
	observe(a.audit.read)
	observe(a.audit.test)
	if len(a.audit.remaining) < len(m.Files) || !strings.Contains(a.tool("task_review", object{"task_id": a.current.ID, "review": json.RawMessage(validPass)}), `"success":false`) {
		t.Fatal("accepted without complete source reads")
	}
	for command := range a.audit.remaining {
		observe(command)
	}
	review(t, a, validPass)
	a.completed("completed")
	c := checkBook(t, a, "PASS")
	if c.ReviewedManifest != m.digest() {
		t.Fatal("unbound review")
	}
	return a
}

func TestInitialManifest(t *testing.T) {
	a := initialReview(t, false)
	c := checkBook(t, a, "PASS")
	unbound := c
	unbound.ReviewedManifest = ""
	if _, err := deliveryFiles(&unbound); err == nil {
		t.Fatal("missing review")
	}
	bad := c
	bad.Approved = map[string]fileStamp{"other.go": c.Approved["main.go"]}
	if _, err := deliveryFiles(&bad); err == nil {
		t.Fatal("wrong file")
	}
	c = runDelivery(t, a)
	if len(c.Steps) != 2 || c.Steps[1].Result != "SUCCEEDED" || c.CommittedSnapshot == "" {
		t.Fatal(c.Steps)
	}
	if out, err := gitInfo("ls-tree", "--name-only", "HEAD"); err != nil || out != "main.go" {
		t.Fatal(out, err)
	}
	if msg, err := gitInfo("log", "-1", "--format=%an %ae %cn %ce %B"); err != nil || msg != "DuoTest "+testMail+" DuoTest "+testMail+" Apply reviewed changes" {
		t.Fatal("unexpected public metadata")
	}
	gitCmd(t, "switch", "--orphan", "unborn")
	writeFile(t, "other.go", "package main")
	if s := snap(t); s.Head != "unborn" || len(s.untracked) != 1 || initialPreflight() == nil {
		t.Fatal("orphan branch accepted")
	}
}

func TestPublicCommit(t *testing.T) {
	a := initialReview(t, false)
	c := checkBook(t, a, "PASS")
	reject := func() {
		if _, cmd, _, err := c.deliveryStep(); err == nil || cmd != nil {
			t.Fatal("identity drift allowed")
		}
	}
	for _, key := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Run(key, func(t *testing.T) { t.Setenv(key, "test@example.invalid"); reject() })
	}
	for _, mail := range []string{"test@example.invalid", "Other" + "@users.noreply.github.com"} {
		gitCmd(t, "config", "user.email", mail)
		if publicIdentity() != "" {
			t.Fatal("invalid email accepted")
		}
		reject()
	}
	gitCmd(t, "config", "user.email", "DuoTest"+"@users.noreply.github.com")
	if publicIdentity() == "" {
		t.Fatal("valid legacy identity rejected")
	}
	reject()
	gitCmd(t, "config", "user.email", testMail)
	if err := os.WriteFile(".git/hooks/commit-msg", []byte("#!/bin/sh\necho "+c.Task.ID+" >> \"$1\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	c = runDelivery(t, a)
	if len(c.Steps) != 2 || c.Steps[1].Result != "FAILED" {
		t.Fatal("message rewrite")
	}
	if _, err := gitInfo("rev-parse", "--verify", "HEAD"); err == nil {
		t.Fatal("ref moved")
	}
}

func TestInitialDrift(t *testing.T) {
	for _, kind := range []string{"extra", "bytes", "mode"} {
		t.Run(kind, func(t *testing.T) {
			a := initialReview(t, false)
			switch kind {
			case "extra":
				writeFile(t, "extra.go", "unapproved")
			case "bytes":
				writeFile(t, "main.go", "edited")
			case "mode":
				if err := os.Chmod("main.go", 0700); err != nil {
					t.Fatal(err)
				}
			}
			a.reconcile()
			c := checkBook(t, a, "STALE")
			if a.shipping != "" || len(c.Steps) != 1 || c.Steps[0].Result != "FAILED" {
				t.Fatal(c.Steps)
			}
			if out, err := gitInfo("ls-files"); err != nil || out != "" {
				t.Fatal("index changed")
			}
		})
	}
}

func TestManifestBoundaries(t *testing.T) {
	for _, name := range []string{"../main.go", "logs/a.go", "dist/out.md", "testdata/v2.2/repro/gate.sh", "testdata/join/readonly_test.go", "registry.json", "private/x.md", ".env", "cert.pem", "session.db", "secret.sh", "x.log.md", ".ssh/info.md"} {
		if initialSource(name) {
			t.Fatal(name)
		}
	}
	tempRepo(t)
	writeFile(t, "main.go", "package main")
	gitCmd(t, "add", "main.go")
	writeFile(t, "extra.go", "package main")
	if err := initialPreflight(); err == nil {
		t.Fatal("nonempty index")
	}
	if err := os.Symlink("main.go", "link.go"); err != nil {
		t.Fatal(err)
	}
	if _, err := capture(); err == nil {
		t.Fatal("symlink accepted")
	}
}

func TestReleaseInputs(t *testing.T) {
	a := initialReview(t, true)
	c := checkBook(t, a, "PASS")
	for _, kind := range []string{"archive", "sums", "notes", "symlink", "parent", "origin", "tag"} {
		t.Run(kind, func(t *testing.T) {
			if phase, _, _, err := c.deliveryStep(); err != nil || phase != "check-repo" {
				t.Fatal(phase, err)
			}
			swap := func(name, link string) {
				if os.Rename(name, "original") != nil || os.Symlink(link, name) != nil {
					t.Fatal("fixture")
				}
				t.Cleanup(func() {
					if os.Remove(name) != nil || os.Rename("original", name) != nil {
						t.Fatal("restore fixture")
					}
				})
			}
			switch kind {
			case "archive":
				t.Cleanup(func() { assetFixture(t) })
				writeFile(t, archivePath, "changed")
			case "sums":
				t.Cleanup(func() { assetFixture(t) })
				writeFile(t, sumsPath, strings.Repeat("0", 64)+"  "+archiveName+"\n")
			case "notes":
				t.Cleanup(func() { assetFixture(t) })
				writeFile(t, notesName, "other")
			case "parent":
				swap("dist", "original")
			case "symlink":
				swap(archivePath, "../../original")
			case "origin":
				t.Cleanup(func() { gitCmd(t, "remote", "set-url", "origin", "https://github.com/demo/fixture.git") })
				gitCmd(t, "remote", "set-url", "origin", "https://github.com/demo/other.git")
			case "tag": // An unborn repo can already contain a tagged blob.
				hash, err := gitInfo("hash-object", "-w", "main.go")
				if err != nil {
					t.Fatal(err)
				}
				gitCmd(t, "update-ref", "refs/tags/"+version, hash)
			}
			if _, cmd, _, err := c.deliveryStep(); err == nil || cmd != nil {
				t.Fatal("expected preflight failure")
			}
		})
	}
}

func TestReleaseScope(t *testing.T) {
	publicFixture(t)
	assetFixture(t)
	gitCmd(t, "remote", "add", "origin", "https://github.com/demo/fixture.git")
	grant := "交付：commit push tag " + version + " release"
	p := authorize(grant)
	c := checkpoint{Task: task{Delivery: p}}
	cmd, err := c.releaseCommand("demo/fixture", "sha")
	if err != nil || len(cmd) != 10 || cmd[9] != "--generate-notes" {
		t.Fatal(cmd, err)
	}
	p.Repo = "demo/fixture"
	m, err := p.prepareManifest(snap(t))
	if err != nil {
		t.Fatal(err)
	}
	q := authorize("发布清单：demo/fixture " + m.digest() + "\n" + grant)
	writeFile(t, "other.go", "work")
	if q == nil || q.Initial {
		t.Fatal(q)
	}
	if _, err = q.prepareManifest(snap(t)); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(notesName)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, notesName, string(b)+"more")
	if _, err = q.prepareManifest(snap(t)); err == nil {
		t.Fatal("notes drift")
	}
}

func TestReleaseControllerOffline(t *testing.T) {
	for _, mode := range []string{"success", "tag-exists", "release-exists", "wrong-sha", "publish-error"} {
		t.Run(mode, func(t *testing.T) {
			a := initialReview(t, true)
			var phases []string
			for i := 0; i < 16; i++ {
				a.reconcile()
				if a.shipping == "" {
					break
				}
				c := checkBook(t, a, "PASS")
				s := c.Steps[len(c.Steps)-1]
				phases = append(phases, s.Phase)
				var msg struct{ Params struct{ Command []string } }
				if err := json.Unmarshal([]byte(a.sent[len(a.sent)-1]), &msg); err != nil {
					t.Fatal(err)
				}
				cmd := msg.Params.Command
				code, out := 0, ""
				switch s.Phase {
				case "stage", "commit", "tag":
					if cmd[0] != "git" || cmd[1] != map[string]string{"stage": "add", "commit": "-c", "tag": "tag"}[s.Phase] || s.Phase == "commit" && (cmd[2] != "hook.duocheck.event=reference-transaction" || cmd[5] != "commit") {
						t.Fatal(cmd)
					}
					if result, err := exec.Command(cmd[0], cmd[1:]...).CombinedOutput(); err != nil {
						t.Fatal(err, string(result))
					}
				case "push", "push-tag":
					if cmd[0] != "git" || cmd[1] != "push" || !strings.HasPrefix(cmd[len(cmd)-1], s.Commit+":refs/") {
						t.Fatal(cmd)
					}
				case "check-repo":
					out = `{"full_name":"demo/fixture","permissions":{"push":true}}`
				case "check-releases", "verify-releases":
					out = "[[]]"
					if mode == "release-exists" {
						out = fmt.Sprintf(`[[],[{"tag_name":%q}]]`, version)
					}
				case "check-refs":
					if mode == "tag-exists" {
						out = strings.Repeat("1", 40) + "\trefs/tags/" + version + "\n"
					}
				case "check-tag", "verify-refs":
					out = s.Commit + "\t" + c.Task.Delivery.Branch + "\n"
					if s.Phase == "verify-refs" {
						hash := s.Commit
						if mode == "wrong-sha" {
							hash = strings.Repeat("1", 40)
						}
						out += hash + "\trefs/tags/" + version + "\n"
					}
				case "release":
					if strings.Join(cmd[:10], " ") != "gh release create "+version+" --repo github.com/demo/fixture --verify-tag --target "+s.Commit+" --notes-file" || len(cmd) != 13 {
						t.Fatal(cmd)
					}
					for j, path := range []string{notesName, archivePath, sumsPath} {
						b, err := os.ReadFile(cmd[10+j])
						want, e := os.ReadFile(path)
						if err != nil || e != nil || !bytes.Equal(b, want) || filepath.Base(cmd[10+j]) != filepath.Base(path) {
							t.Fatal(path)
						}
					}
					if mode == "publish-error" {
						code = 1
					}
				default:
					t.Fatal(s.Phase)
				}
				a.fromServer(encode(object{"id": json.RawMessage(a.shipping), "result": object{"exitCode": code, "stdout": out}}))
			}
			c := checkBook(t, a, "PASS")
			last := c.Steps[len(c.Steps)-1]
			want := map[string]string{"success": "release", "publish-error": "release", "wrong-sha": "verify-refs", "release-exists": "check-releases", "tag-exists": "check-refs"}[mode]
			if last.Phase != want || (last.Result == "SUCCEEDED") != (mode == "success") || a.active.kind != "alert" || a.shipping != "" {
				t.Fatal(phases, last)
			}
			a.reconcile()
			if len(checkBook(t, a, "PASS").Steps) != len(phases) {
				t.Fatal("replayed step")
			}
		})
	}
}
