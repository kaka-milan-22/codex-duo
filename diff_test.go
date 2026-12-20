package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDiffPages(t *testing.T) {
	input := "header\n" + strings.Repeat("你", diffPageBytes) + "\n" + strings.Repeat("x", diffPageBytes) + "tail"
	var rebuilt strings.Builder
	for _, page := range splitDiff(input) {
		if page.sent || len(page.text) == 0 || len(page.text) > diffPageBytes || !utf8.ValidString(page.text) {
			t.Fatal("invalid page boundary")
		}
		rebuilt.WriteString(page.text)
	}
	if rebuilt.String() != input {
		t.Fatal("changed diff bytes")
	}
}

func TestLargeTrackedDiff(t *testing.T) {
	publicFixture(t)
	writeFile(t, "file", strings.Repeat("before\n", 17000))
	gitCmd(t, "add", "file")
	gitCmd(t, "commit", "-qm", "fixture")
	writeFile(t, "file", strings.Repeat("after\n", 17000))
	gitCmd(t, "add", "file")
	s := snap(t)
	if len(s.Diff) <= maxInlineDiff || !strings.HasSuffix(s.Diff, "+after\n") {
		t.Fatal("truncated tracked diff")
	}
	writeFile(t, "file", strings.Repeat("after\n", 16999)+"changed tail\n")
	if snap(t).ID == s.ID {
		t.Fatal("tail edit missed")
	}
	writeFile(t, "file", strings.Repeat("x", maxDiff+1))
	if _, err := capture(); err == nil || !strings.Contains(err.Error(), "file type or size") {
		t.Fatal("single file limit lost", err)
	}
}

func TestDiffLimits(t *testing.T) {
	tempRepo(t)
	// Synthetic patch with a single long line, exactly at the inline limit.
	const file = "sample"
	const overhead = len("\n--- /dev/null\n+++ b/sample\n+\n")
	h := newHarness()
	for _, size := range []int{maxInlineDiff, maxInlineDiff + 1} {
		writeFile(t, file, strings.Repeat("x", size-overhead))
		s := snap(t)
		task := &task{Head: s.Head, Snapshot: s.ID, untracked: baselineFiles{}}
		_, ctx, err := h.prepareReview(task)
		if err != nil || len(s.Diff) != size || strings.Contains(ctx, "task_diff") != (size > maxInlineDiff) {
			t.Fatal("inline boundary", size, err)
		}
	}
	writeFile(t, file, "\xff")
	s := snap(t)
	if _, _, err := h.prepareReview(&task{Head: s.Head, Snapshot: s.ID}); err == nil {
		t.Fatal("lossy JSON encoding allowed")
	}
	writeFile(t, file, "a\x00b")
	if _, err := capture(); err == nil {
		t.Fatal("binary accepted")
	}
	for i := 0; i < maxPatchBytes/maxDiff+1; i++ {
		writeFile(t, fmt.Sprintf("file%d", i), strings.Repeat("z", maxDiff))
	}
	writeFile(t, file, "text")
	if _, err := capture(); err == nil || !strings.Contains(err.Error(), "additions exceed") {
		t.Fatal("oversized synthetic patch", err)
	}
	gitCmd(t, "add", ".")
	// On an unborn branch staged files are still synthetic additions.
	gitCmd(t, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "fixture")
	for i := 0; i < maxPatchBytes/maxDiff+1; i++ {
		writeFile(t, fmt.Sprintf("file%d", i), "replacement")
	}
	if _, err := capture(); err == nil || !strings.Contains(err.Error(), "git diff output exceeds") {
		t.Fatal("oversized tracked patch", err)
	}
}

// Reproduce a dirty tracked baseline plus new untracked work. A review must
// include every changed byte, without ever injecting the whole patch.
func TestLargeMixedReview(t *testing.T) {
	publicFixture(t)
	writeFile(t, "tracked", "original\n")
	gitCmd(t, "add", "tracked")
	gitCmd(t, "commit", "-qm", "fixture")
	writeFile(t, "tracked", strings.Repeat("baseline edit\n", 8000))
	writeFile(t, "prior", "unchanged baseline\n")
	a, b := pair(t)
	a.cfg.strictReview = true
	assign(t, a)
	a.completed("completed")
	relay(a, b)
	writeFile(t, "added", strings.Repeat("diff marker\n", 9000))
	deliverAttempt(t, a, b, 0)
	task := a.current
	s, err := matchesSnapshot(task)
	if err != nil || s.ID != snap(t).ID || !strings.Contains(s.Diff, "diff marker") || strings.Contains(s.Diff, "unchanged baseline") {
		t.Fatal("wrong snapshot or baseline", err)
	}
	prompt := a.sent[len(a.sent)-1]
	if !strings.Contains(prompt, "task_diff") || strings.Contains(prompt, "diff marker") || len(prompt) > maxInlineDiff {
		t.Fatal("unbounded or missing review prompt")
	}
	pages := len(a.audit.pages)
	if pages < 2 {
		t.Fatal("expected paged review")
	}
	fetch := func(h *harness, id string, page int, want bool) string {
		t.Helper()
		got := h.tool("task_diff", object{"task_id": id, "page": page})
		var r struct {
			Result struct {
				Success      bool
				ContentItems []struct{ Text string }
			}
		}
		if json.Unmarshal([]byte(got), &r) != nil || r.Result.Success != want || len(r.Result.ContentItems) != 1 {
			t.Fatalf("unexpected page %d response", page)
		}
		return r.Result.ContentItems[0].Text
	}
	fetch(b, task.ID, 1, false)
	fetch(a, "other", 1, false)
	fetch(a, task.ID, 0, false)
	fetch(a, task.ID, pages+1, false)
	var rebuilt strings.Builder
	for i := 1; i < pages; i++ {
		rebuilt.WriteString(fetch(a, task.ID, i, true))
	}
	fetch(a, task.ID, 1, true)
	got := a.tool("task_review", object{"task_id": task.ID, "review": json.RawMessage(validPass)})
	if !strings.Contains(got, fmt.Sprintf("page %d of %d", pages, pages)) || a.stagedReview != nil {
		t.Fatal("missing page did not prevent PASS", got)
	}
	rebuilt.WriteString(fetch(a, task.ID, pages, true))
	if rebuilt.String() != s.Diff {
		t.Fatal("pages differ from reviewed patch")
	}
	review(t, a, validPass)
	fetch(a, task.ID, 1, false)
	a.completed("completed")
	checkBook(t, a, "PASS")
	if a.audit != nil {
		t.Fatal("patch retained after review")
	}
}

func TestReviewExistingDiff(t *testing.T) {
	tempRepo(t)
	writeFile(t, "one", strings.Repeat("a", 120<<10))
	writeFile(t, "two", strings.Repeat("b", 120<<10))
	a, b := pair(t)
	a.begin()
	req := requestFor("B")
	req.ReviewExisting = true
	a.tool("task_assign", req)
	if a.current == nil || !a.current.ReviewExisting {
		t.Fatal("missing review scope")
	}
	a.tool("task_wait", object{"task_id": a.current.ID})
	deliverAttempt(t, a, b, 0)
	if a.audit.read != "cat -- one two" || len(a.audit.pages) == 0 {
		t.Fatal("task_wait missed existing files")
	}
	c := checkBook(t, a, "REVIEWING")
	if len(c.Untracked) != 2 || len(c.Initial) != 2 || c.Baseline != c.Task.Snapshot {
		t.Fatal("changed baseline or delivery ownership")
	}
	for i := range a.audit.pages {
		a.tool("task_diff", object{"task_id": a.current.ID, "page": i + 1})
	}
	review(t, a, validPass)
	writeFile(t, "two", strings.Repeat("b", 120<<10)+"drift")
	a.completed("completed")
	checkBook(t, a, "FAILED")
	if err := os.Remove("one"); err != nil {
		t.Fatal(err)
	}
	if _, err := captureSnapshot(c.Untracked, true); err == nil {
		t.Fatal("re-review ignored a missing baseline file")
	}
}
