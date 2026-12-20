package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// No tool accepts a delivery grant. Only a complete, affirmative directive
// in the originating human input can authorize this particular task.
type deliveryPlan struct {
	Push     bool   `json:"push"`
	Tag      string `json:"tag,omitempty"`
	Release  string `json:"release,omitempty"`
	Branch   string `json:"branch"`
	Remote   string `json:"origin_digest,omitempty"`
	Initial  bool   `json:"initial,omitempty"`
	Manifest string `json:"manifest_sha256,omitempty"`
	Repo     string `json:"release_repo,omitempty"`
	Identity string `json:"public_identity_sha256,omitempty"`
}
type shipment struct {
	Phase  string `json:"phase"`
	Result string `json:"result"`
	At     string `json:"started_at"`
	End    string `json:"finished_at,omitempty"`
	Commit string `json:"commit,omitempty"`
	Exit   *int   `json:"exit,omitempty"`
	Reason string `json:"reason,omitempty"`
}

var directive = regexp.MustCompile(`(?i)^(?:交付[：:]\s*|(?:请)?(?:审核|验收)通过后[，, ]*(?:请)?)(?:git )?(?:commit|提交代码|提交)(?:(?:[，,、 ]+|并且?|然后| and | & ) *(?:git )?(push|推送|推送到origin))?(?: tag ([A-Za-z0-9][A-Za-z0-9_.-]{0,63}))?(?: (local-release|release))?[。.]?$`)

var fenceLine = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})(.*)$")
var scopeLine = regexp.MustCompile(`^(首发|首发发布|发布)清单[：:] *(?:([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+) )?([0-9a-f]{64})$`)
var ambiguousGrant = regexp.MustCompile(`(?i)引用|示例|例子|原文|转述|不授权|未授权|(?:禁止|不要|不得|不允许|先别|不可|别)\s*(?:自动|实际|正式|直接|进行|git\s+)*(?:执行|交付|发布|提交|推送|授权|操作|打标|commit|push|tag|release)|\b(quote[ds]?|examples?|do not|don't|never|not authorized)\b`)
var failureGate = regexp.MustCompile(`((?:如果|若|如)[^，,。！？]*验收[^，,。！？]*(失败|未通过|不通过)[，,]\s*)不得发布`)

func authorize(text string) *deliveryPlan {
	// Only an unindented final line can grant delivery. Do not interpret
	// punctuation as a line break or strip indentation from the first line.
	text = strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), " \t\n")
	if strings.ContainsAny(text, "\r\x00") {
		return nil
	}
	lines := strings.Split(text, "\n")
	m := directive.FindStringSubmatch(lines[len(lines)-1])
	if m == nil {
		return nil
	}
	p := &deliveryPlan{Push: m[1] != "", Tag: m[2], Release: strings.ToLower(m[3])}
	var fence string
	for i, line := range lines[:len(lines)-1] {
		f := fenceLine.FindStringSubmatch(line)
		if fence != "" {
			if f != nil && strings.HasPrefix(f[1], fence) && strings.Trim(f[2], " \t") == "" {
				fence = ""
			}
			continue
		}
		if f != nil {
			if strings.ContainsAny(f[2], "`~") {
				return nil
			}
			fence = f[1]
			continue
		}
		trimmed := strings.TrimSpace(line)
		if strings.Contains(line, "```") || strings.Contains(line, "~~~") || directive.MatchString(trimmed) ||
			strings.HasPrefix(trimmed, ">") || strings.HasPrefix(trimmed, "交付：") || strings.HasPrefix(trimmed, "交付:") {
			return nil
		}
		if strings.HasPrefix(trimmed, "首发清单") || strings.HasPrefix(trimmed, "发布清单") || strings.HasPrefix(trimmed, "首发发布清单") {
			scope := scopeLine.FindStringSubmatch(line)
			if scope == nil || i != len(lines)-2 || (scope[1] != "首发") != (scope[2] != "") {
				return nil
			}
			p.Initial, p.Repo, p.Manifest = strings.HasPrefix(scope[1], "首发"), scope[2], scope[3]
			if (p.Release == "release") != (p.Repo != "") || p.Repo != "" && (!validRepo.MatchString(p.Repo) || !p.Push || p.Tag != version) {
				return nil
			}
		} else if ambiguousGrant.MatchString(failureGate.ReplaceAllString(trimmed, "$1")) {
			return nil
		}
	}
	if fence != "" {
		return nil
	}
	if p.Initial || p.Release == "release" {
		p.Identity = publicIdentity()
	}
	p.Branch, _ = gitInfo("symbolic-ref", "HEAD")
	if p.Push {
		p.Remote = originDigest()
	}
	return p
}

const commitMessage = "Apply reviewed changes"

func identityDigest(id string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(id))) }

func publicIdentity() string {
	name, e := gitInfo("config", "--get", "user.name")
	if e != nil || strings.Contains(name, "--") || !regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,37}[a-zA-Z0-9])?$`).MatchString(name) {
		return ""
	}
	mail, e := gitInfo("config", "--get", "user.email")
	if e != nil || !regexp.MustCompile(`(?i)^([1-9][0-9]*\+)?`+name+`@users\.noreply\.github\.com$`).MatchString(mail) {
		return ""
	}
	id := name + " <" + mail + ">"
	for _, role := range []string{"GIT_AUTHOR_IDENT", "GIT_COMMITTER_IDENT"} {
		if actual, err := gitInfo("var", role); err != nil || !strings.HasPrefix(actual, id+" ") {
			return ""
		}
	}
	return identityDigest(id)
}

// Only canonical headers are public. Check raw bytes before the ref moves
// and again before pushing, without mailmap, replacement objects or trimming.
func (p *deliveryPlan) publicCommit(oid string) bool {
	raw, err := exec.Command("git", "--no-replace-objects", "cat-file", "commit", oid).Output()
	const ident = ` ([^\n]+) [0-9]+ [+-][0-9]{4}\n`
	fields := regexp.MustCompile(`^tree [0-9a-f]+\n(parent [0-9a-f]+\n)?author` + ident + "committer" + ident + "\n" + commitMessage + "\n$").FindSubmatch(raw)
	return err == nil && fields != nil && string(fields[2]) == string(fields[3]) && identityDigest(string(fields[2])) == p.Identity
}
func gitInfo(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", args...).Output()
	return strings.TrimSpace(string(out)), err
}
func originDigest() string {
	s, e := gitInfo("remote", "get-url", "--push", "--all", "origin")
	if e != nil || s == "" || strings.Contains(s, "\n") {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))
}

// Git 2.54 supports additive config hooks. No hooks are installed into
// the repo, existing hook files and Git settings remain in effect.
func guardedOptions(opts []string) []string {
	n, _ := strconv.Atoi(os.Getenv("GIT_CONFIG_COUNT"))
	if n < 0 || n > 1000 {
		return opts
	}
	set := func(k, v string) { opts = append(opts, "-c", "shell_environment_policy.set."+k+"="+strconv.Quote(v)) }
	for _, event := range []string{"reference-transaction", "pre-commit", "pre-push"} {
		name := "hook.codexduo" + strings.ReplaceAll(event, "-", "")
		for _, kv := range [][2]string{{name + ".event", event}, {name + ".command", "false"}} {
			set(fmt.Sprint("GIT_CONFIG_KEY_", n), kv[0])
			set(fmt.Sprint("GIT_CONFIG_VALUE_", n), kv[1])
			n++
		}
	}
	set("GIT_CONFIG_COUNT", strconv.Itoa(n))
	return opts
}

func deliveryFiles(c *checkpoint) ([]string, error) {
	if p := c.Task.Delivery; p != nil && (p.Initial || p.Repo != "" || p.Manifest != "") {
		scoped, err := c.scopedFiles()
		if err != nil || p.Initial {
			return scoped, err
		}
	}
	var files []string
	for _, f := range c.Task.Dirty {
		if a, ok := c.Approved[f]; !ok || a != c.Initial[f] {
			return nil, errors.New("pre-existing changes overlap task")
		}
	}
	owned := map[string]bool{}
	for _, r := range c.Results {
		for _, name := range r.Edits {
			owned[name] = true
		}
		if r.Source == "task_report" {
			for _, name := range r.Files {
				owned[name] = true
			}
		}
	}
	for f := range c.Approved {
		if _, ok := c.Initial[f]; ok {
			continue
		}
		if !owned[f] {
			return nil, errors.New("file not attributed to this worker attempt")
		}
		lower := "/" + strings.ToLower(f)
		if !allowed(f) || strings.Contains(lower, "/logs/") || strings.HasSuffix(lower, ".log") || strings.HasSuffix(lower, ".jsonl") || strings.Contains(lower, "/codex-duo-") {
			return nil, errors.New("sensitive or log path in delivery")
		}
		files = append(files, f)
	}
	if len(files) == 0 {
		return nil, errors.New("no isolated task files to commit")
	}
	sort.Strings(files)
	return files, nil
}

// Run from the Git reference-transaction prepared hook. Check the *actual*
// proposed tree and parent, including effects of other installed hooks.
func verifyCommit(c *checkpoint, oid string) error {
	if p := c.Task.Delivery; p != nil && (p.Initial || p.Release == "release") && !p.publicCommit(oid) {
		return errors.New("unapproved public commit metadata")
	}
	files, err := deliveryFiles(c)
	if err != nil {
		return err
	}
	parents, e := gitInfo("show", "-s", "--format=%P", oid)
	if e != nil || !(parents == c.Task.Head || parents == "" && c.Task.Head == "unborn") {
		return errors.New("commit parent mismatch")
	}
	paths, e := gitInfo("diff-tree", "--root", "--no-renames", "--no-commit-id", "-r", "--name-only", "-z", oid)
	if e != nil || paths != strings.Join(files, "\x00")+"\x00" {
		return errors.New("commit paths differ from approved task")
	}
	for _, path := range files {
		stamp := c.Approved[path]
		wantMode := "100644"
		if stamp.Mode&0111 != 0 {
			wantMode = "100755"
		}
		mode, e := gitInfo("ls-tree", oid, "--", path)
		if e != nil || !strings.HasPrefix(mode, wantMode+" blob ") {
			return errors.New("file mode mismatch")
		}
		out, e := exec.Command("git", "cat-file", "blob", oid+":"+path).Output()
		if e != nil || sha256.Sum256(out) != stamp.Hash {
			return errors.New("commit contents differ from reviewed bytes")
		}
	}
	return nil
}

func verifyRef(id, phase string) error {
	if phase != "prepared" {
		return nil
	}
	root, e := projectRoot()
	if e != nil {
		return e
	}
	c, e := (journal{projectDir(root)}).read()
	if e != nil || c.Task.ID != id || c.Task.State != "PASS" || c.Task.Delivery == nil || len(c.Steps) == 0 {
		return errors.New("no reviewed delivery")
	}
	step := c.Steps[len(c.Steps)-1]
	if step.Result != "RUNNING" || step.Phase != "commit" {
		return errors.New("wrong delivery phase")
	}
	scan := bufio.NewScanner(os.Stdin)
	found := false
	for scan.Scan() {
		f := strings.Fields(scan.Text())
		if len(f) == 3 && f[2] == "AUTO_MERGE" && strings.Trim(f[1], "0") == "" {
			found = true
			continue
		}
		if len(f) != 3 || f[2] != "HEAD" && f[2] != c.Task.Delivery.Branch {
			return errors.New("unexpected ref")
		}
		if e := verifyCommit(&c, f[1]); e != nil {
			return e
		}
		found = true
	}
	if !found || scan.Err() != nil {
		return errors.New("no proposed ref")
	}
	return nil
}

func (c *checkpoint) deliveryStep() (string, []string, string, error) {
	p := c.Task.Delivery
	if (p.Initial || p.Release == "release") && (p.Identity == "" || p.Identity != publicIdentity()) {
		return "preflight", nil, "", errors.New("public Git identity missing or changed")
	}
	files, e := deliveryFiles(c)
	if e != nil {
		return "preflight", nil, "", e
	}
	if p.Release != "" && (p.Tag == "" || p.Release == "release" && !p.Push) {
		return "preflight", nil, "", errors.New("release requires an explicit tag and remote release also requires push")
	}
	if p.Tag != "" {
		if _, err := gitInfo("check-ref-format", "refs/tags/"+p.Tag); err != nil {
			return "preflight", nil, "", errors.New("invalid tag")
		}
	}
	branch, e := gitInfo("symbolic-ref", "HEAD")
	if e != nil || !strings.HasPrefix(branch, "refs/heads/") || p.Branch != branch {
		return "preflight", nil, "", errors.New("branch changed")
	}
	done := map[string]bool{}
	oid := ""
	for _, s := range c.Steps {
		if s.Result != "SUCCEEDED" {
			return "preflight", nil, "", errors.New("previous step not confirmed")
		}
		done[s.Phase] = true
		if s.Commit != "" {
			oid = s.Commit
		}
	}
	var repo string
	if p.Release == "release" {
		repo, e = p.githubTarget()
		if e != nil {
			return "preflight", nil, "", e
		}
		if !done["tag"] {
			err := exec.Command("git", "show-ref", "--verify", "--quiet", "refs/tags/"+p.Tag).Run()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 {
				return "preflight", nil, "", errors.New("local tag exists or cannot be checked")
			}
		}
		for _, phase := range []string{"check-repo", "check-releases", "check-refs"} {
			if !done[phase] {
				return phase, remoteProbe(phase, repo, p), oid, nil
			}
		}
	}
	if !done["stage"] {
		s, err := capture()
		if err != nil || s.ID != c.Task.Snapshot {
			return "snapshot", nil, "", errors.New("snapshot changed before delivery")
		}
		if len(s.Files) != len(s.stamps) {
			return "preflight", nil, "", errors.New("automatic delivery does not support deleted files")
		}
		if p.Initial {
			if _, err := p.prepareManifest(s); err != nil {
				return "preflight", nil, "", err
			}
		}
		if hooks, err := gitInfo("-c", "hook.duoprobe.event=reference-transaction", "-c", "hook.duoprobe.command=false", "hook", "list", "reference-transaction"); err != nil || !strings.Contains(hooks, "duoprobe") {
			return "preflight", nil, "", errors.New("Git config hooks unavailable")
		}
		return "stage", append([]string{"git", "add", "--intent-to-add", "--"}, files...), "", nil
	}
	if !done["commit"] {
		s, err := capture()
		if err != nil || s.Head != c.Task.Head || len(s.stamps) != len(c.Approved) {
			return "snapshot", nil, "", errors.New("changed before commit")
		}
		for name, f := range c.Approved {
			if s.stamps[name] != f {
				return "snapshot", nil, "", errors.New("file changed before commit")
			}
		}
		if p.Initial {
			if staged, err := gitInfo("diff", "--cached", "--name-only", "--no-ext-diff"); err != nil || staged != "" || len(s.untracked) != 0 {
				return "snapshot", nil, "", errors.New("unexpected initial index changes")
			}
		}
		exe, err := os.Executable()
		if err != nil {
			return "commit", nil, "", err
		}
		if !regexp.MustCompile(`^task-[A-Za-z0-9-]+$`).MatchString(c.Task.ID) {
			return "commit", nil, "", errors.New("invalid task id")
		}
		hook := "'" + strings.ReplaceAll(exe, "'", "'\\''") + "' _verify-ref " + c.Task.ID
		args := []string{"git", "-c", "hook.duocheck.event=reference-transaction", "-c", "hook.duocheck.command=" + hook, "commit", "--only", "-m", commitMessage, "--"}
		return "commit", append(args, files...), "", nil
	}
	head, err := gitInfo("rev-parse", "--verify", "HEAD")
	if err != nil || oid == "" || head != oid || verifyCommit(c, oid) != nil {
		return "verify", nil, oid, errors.New("HEAD differs from approved commit")
	}
	if snap, err := capture(); err != nil || snap.ID != c.CommittedSnapshot {
		return "verify", nil, oid, errors.New("worktree changed after commit")
	}
	if p.Repo != "" {
		for _, path := range []string{notesName, "LICENSE", "THIRD_PARTY_NOTICES.txt"} {
			_, stamp, err := readInput(path, maxDiff)
			blob, gitErr := exec.Command("git", "cat-file", "blob", oid+":"+path).Output()
			if err != nil || gitErr != nil || sha256.Sum256(blob) != stamp.Hash {
				return "verify", nil, oid, errors.New("release documents differ from the approved commit")
			}
		}
	}
	if p.Push && !done["push"] {
		if p.Remote == "" || originDigest() != p.Remote {
			return "push", nil, oid, errors.New("origin missing or changed")
		}
		return "push", []string{"git", "push", "--no-follow-tags", "--recurse-submodules=no", "origin", oid + ":" + p.Branch}, oid, nil
	}
	if p.Tag != "" && !done["tag"] {
		return "tag", []string{"git", "tag", "--", p.Tag, oid}, oid, nil
	}
	if p.Tag != "" {
		tag, err := gitInfo("rev-parse", "--verify", "refs/tags/"+p.Tag+"^{commit}")
		if err != nil || tag != oid {
			return "verify", nil, oid, errors.New("tag mismatch")
		}
	}
	if p.Release == "release" {
		if !done["check-tag"] {
			return "check-tag", remoteProbe("check-tag", repo, p), oid, nil
		}
		if !done["push-tag"] {
			return "push-tag", []string{"git", "push", "--no-follow-tags", "--recurse-submodules=no", "origin", oid + ":refs/tags/" + p.Tag}, oid, nil
		}
		for _, phase := range []string{"verify-releases", "verify-refs"} {
			if !done[phase] {
				return phase, remoteProbe(phase, repo, p), oid, nil
			}
		}
		if !done["release"] {
			cmd, err := c.releaseCommand(repo, oid)
			return "release", cmd, oid, err
		}
	}
	if p.Release == "local-release" && !done["local-release"] {
		dir := filepath.Join("/tmp", c.latest().Project)
		return "local-release", []string{"git", "archive", "--format=tar.gz", "--output=" + filepath.Join(dir, c.Task.ID+".tar.gz"), oid}, oid, nil
	}
	return "", nil, oid, nil
}

// Each side effect is claimed before sending command/exec. A lost response
// is an unknown result requiring inspection, not permission to retry.
func (l *loop) writeStep(c *checkpoint, s shipment, finish bool) bool {
	next, err := l.journal.update(func(n *checkpoint) error {
		if n.Task.ID != c.Task.ID || n.Task.State != "PASS" || !l.owns(n) || n.Notified != "" || len(n.Steps) != len(c.Steps) {
			return errConflict
		}
		if finish {
			if s.Phase == "commit" && s.Result == "SUCCEEDED" {
				n.CommittedSnapshot = c.CommittedSnapshot
			}
			if len(n.Steps) == 0 || n.Steps[len(n.Steps)-1].Result != "RUNNING" {
				return errConflict
			}
			n.Steps[len(n.Steps)-1] = s
		} else {
			n.Steps = append(n.Steps, s)
		}
		return nil
	})
	if err != nil {
		l.storeError(err)
		return false
	}
	*c = next
	data := fields(s)
	data["task_id"], data["snapshot"], data["event_id"] = c.Task.ID, c.Task.Snapshot, fmt.Sprintf("%s/delivery/%d/%s", c.Task.ID, len(c.Steps), s.Result)
	l.event("delivery.step", data)
	l.lastDelivery = s.Phase + " " + s.Result + " " + s.Commit
	l.notice("交付 · " + l.lastDelivery + " " + s.Reason)
	return true
}
func (l *loop) delivered(code *int, reason string, stdout ...*string) {
	if l.releaseDir != "" {
		os.RemoveAll(l.releaseDir)
		l.releaseDir = ""
	}
	l.shipping, l.shipDeadline = "", nil
	c, err := l.journal.read()
	if err != nil {
		l.storeError(err)
		return
	}
	if len(c.Steps) == 0 {
		return
	}
	step := c.Steps[len(c.Steps)-1]
	step.End, step.Exit = nowStamp(), code
	step.Result = "SUCCEEDED"
	if code == nil || *code != 0 {
		step.Result = "FAILED"
		if code != nil {
			reason = fmt.Sprintf("%s exit %d", step.Phase, *code)
		}
		if step.Phase == "commit" {
			if oid, e := gitInfo("rev-parse", "HEAD"); e == nil && oid != c.Task.Head {
				step.Commit = oid
				reason += "; HEAD changed, inspect commit and index manually"
			}
		}
		if reason == "" {
			reason = "no command exit code"
		}
		step.Reason = reason
	} else if strings.HasPrefix(step.Phase, "check-") || strings.HasPrefix(step.Phase, "verify-") {
		if len(stdout) != 1 || stdout[0] == nil {
			step.Result, step.Reason = "FAILED", "missing remote response"
		} else if err := checkProbe(step.Phase, c.Task.Delivery, step.Commit, *stdout[0]); err != nil {
			step.Result, step.Reason = "FAILED", err.Error()
		}
	} else if step.Phase == "commit" {
		oid, err := gitInfo("rev-parse", "HEAD")
		if err != nil || verifyCommit(&c, oid) != nil {
			step.Result, step.Reason = "FAILED", "unable to verify new commit; inspect HEAD"
		} else {
			step.Commit = oid
			snap, err := capture()
			preserved := c.Initial
			if c.Task.Delivery.Initial {
				preserved = nil
			}
			if err != nil || snap.Head != oid || len(snap.stamps) != len(preserved) || len(snap.Files) != len(preserved) {
				step.Result, step.Reason = "FAILED", "post-commit changes detected; inspect worktree before delivery"
			} else {
				c.CommittedSnapshot = snap.ID
				for path, stamp := range preserved {
					if snap.stamps[path] != stamp {
						step.Result, step.Reason = "FAILED", "pre-existing edit changed; inspect worktree"
					}
				}
			}
		}
	}
	if l.writeStep(&c, step, true) {
		l.drain()
	}
}

func (l *loop) ship(c *checkpoint) {
	if l.busy() {
		return
	}
	t := &c.Task
	var last shipment
	if len(c.Steps) > 0 {
		last = c.Steps[len(c.Steps)-1]
	}
	if last.Result == "RUNNING" {
		last.Result, last.End, last.Reason = "FAILED", nowStamp(), "delivery interrupted; outcome unknown, inspect before retry"
		l.writeStep(c, last, true)
		return
	}
	if last.Result != "FAILED" {
		phase, cmd, oid, e := c.deliveryStep()
		if e != nil {
			step := shipment{Phase: phase, Commit: oid, Result: "FAILED", At: nowStamp(), End: nowStamp(), Reason: e.Error()}
			if l.writeStep(c, step, false) && phase == "snapshot" {
				l.change(l.latest, "STALE", "snapshot changed before commit, new review required")
			}
			return
		}
		if phase != "" {
			if phase == "release" && t.Delivery.Repo != "" {
				l.releaseDir = filepath.Dir(cmd[len(cmd)-1])
			}
			if !l.writeStep(c, shipment{Phase: phase, Result: "RUNNING", Commit: oid, At: nowStamp()}, false) {
				if l.releaseDir != "" {
					os.RemoveAll(l.releaseDir)
					l.releaseDir = ""
				}
				return
			}
			// The server uses the session's configured sandbox. No override or
			// escalation on denial. Only release Duo's own per-process Git guards.
			if cmd[0] == "git" && cmd[1] != "ls-remote" {
				cmd = append([]string{"git", "-c", "hook.codexduoreferencetransaction.enabled=false", "-c", "hook.codexduoprecommit.enabled=false", "-c", "hook.codexduoprepush.enabled=false"}, cmd[1:]...)
			}
			l.shipping = l.rpc("command/exec", object{"command": cmd, "cwd": l.cfg.root, "timeoutMs": 60000})
			l.shipDeadline = time.After(70 * time.Second)
			l.publish()
			return
		}
	}
	if l.alertRetries >= 3 || time.Now().Before(l.retryAfter) {
		return
	}
	summary := "独立审核 PASS。实际交付结果 " + string(encode(c.Steps))
	if t.Delivery.Release == "local-release" && last.Result == "SUCCEEDED" {
		summary += " 归档 " + l.journal.dir + "/" + t.ID + ".tar.gz"
	}
	l.enqueue(job{kind: "alert", id: t.ID, attempt: t.attempt(), text: summary + "。仅向用户说明各阶段结果。禁止重试或再次派单。"})
}

// One verification-only round after pre-commit drift, scoped to the same
// task files and original Worker. Never replay implementation or a commit.
func (l *loop) recheck(c *checkpoint) bool {
	if c.Task.Delivery != nil && c.Task.Delivery.Manifest != "" {
		return false
	}
	if c.Task.Recheck != 0 || c.Task.Delivery == nil || len(c.Steps) == 0 || c.Steps[len(c.Steps)-1].Phase != "snapshot" || l.peer.Thread != c.WorkerThread || !alive(c.WorkerPID) {
		return false
	}
	s, err := capture()
	if err != nil || s.Head != c.Task.Head || s.ID == c.Task.Snapshot || len(s.stamps) != len(c.Approved) {
		return false
	}
	for _, name := range c.Task.Dirty {
		if s.stamps[name] != c.Initial[name] {
			return false
		}
	}
	for path := range s.stamps {
		if _, ok := c.Approved[path]; !ok {
			return false
		}
	}
	t := *l.latest
	t.Snapshot = s.ID
	if !l.change(&t, "ASSIGNED", "snapshot changed; verification only, no implementation replay") {
		return false
	}
	l.publish()
	l.deliver("work", &t)
	return true
}

// Only a standalone human directive in the reviewing Master thread can
// extend delivery for its current accepted task. Never retry failed steps.
func (l *loop) extendDelivery(text string) bool {
	if l.cfg.role != "master" || l.latest == nil || l.latest.State != "PASS" || l.current != nil || l.busy() {
		return false
	}
	line := strings.TrimRight(text, " \t\r\n")
	if !directive.MatchString(line) {
		return false
	}
	p := authorize(line)
	if p == nil {
		return false
	}
	c, err := l.journal.update(func(c *checkpoint) error {
		if c.Task.ID != l.latest.ID || c.Task.State != "PASS" || !l.owns(c) || c.ReviewThread != l.thread || c.Notified == "" {
			return errConflict
		}
		for _, s := range c.Steps {
			if s.Result != "SUCCEEDED" {
				return errConflict
			}
		}
		if prev := c.Task.Delivery; prev != nil {
			if prev.Manifest != "" || prev.Branch != p.Branch || prev.Push && prev.Remote != p.Remote || prev.Tag != "" && prev.Tag != p.Tag || prev.Release != "" && prev.Release != p.Release || *prev == *p {
				return errConflict
			}
		}
		c.Task.Delivery = p
		c.Notified = ""
		return nil
	})
	if err != nil {
		l.storeError(err)
		return false
	}
	l.latest.Delivery = p
	l.alertAck = ""
	l.event("delivery.authorized", object{"task_id": c.Task.ID, "push": p.Push, "tag": p.Tag, "release": p.Release})
	return true
}
