package update

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=Ledge Test",
		"GIT_AUTHOR_EMAIL=ledge-test@example.invalid",
		"GIT_COMMITTER_NAME=Ledge Test",
		"GIT_COMMITTER_EMAIL=ledge-test@example.invalid",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func runNextReleaseVersion(t *testing.T, repoDir string) string {
	t.Helper()
	scriptPath, err := filepath.Abs(filepath.Join("..", "..", "scripts", "next-release-version.sh"))
	if err != nil {
		t.Fatalf("resolve script path: %v", err)
	}
	cmd := exec.Command("bash", scriptPath, repoDir)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("next-release-version.sh failed: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func commitFile(t *testing.T, dir, name, content, msg string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	runGit(t, dir, "add", name)
	runGit(t, dir, "commit", "-m", msg)
}

func TestNextReleaseVersionScript(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	commitFile(t, dir, "a.txt", "1\n", "chore: initial commit")

	// 1. No prior stable tags -> v0.1.0.
	if got := runNextReleaseVersion(t, dir); got != "v0.1.0" {
		t.Fatalf("no tags: got %q want v0.1.0", got)
	}

	// Non-stable tags (sdk/v*, prerelease) are ignored for initial baseline.
	runGit(t, dir, "tag", "sdk/v0.1.0")
	runGit(t, dir, "tag", "v0.1.0-rc1")
	if got := runNextReleaseVersion(t, dir); got != "v0.1.0" {
		t.Fatalf("non-stable tags only: got %q want v0.1.0", got)
	}

	// 2. HEAD already tagged with stable vX.Y.Z -> empty output (skip).
	runGit(t, dir, "tag", "-a", "v0.9.0", "-m", "Ledge v0.9.0")
	if got := runNextReleaseVersion(t, dir); got != "" {
		t.Fatalf("already tagged HEAD: got %q want empty", got)
	}

	// 3. Patch bump for fix/chore/ci commits.
	commitFile(t, dir, "a.txt", "2\n", "fix(ui): tighten button spacing")
	got := runNextReleaseVersion(t, dir)
	if got != "v0.9.1" || !IsValidReleaseTag(got) {
		t.Fatalf("fix commit: got %q want v0.9.1", got)
	}

	// 4. Version sorting handles multi-digit minor versions (v0.12.0 > v0.9.0) and ignores prereleases.
	runGit(t, dir, "tag", "v0.12.0")
	runGit(t, dir, "tag", "v0.99.0-rc1")
	commitFile(t, dir, "a.txt", "3\n", "ci: update workflow")
	got = runNextReleaseVersion(t, dir)
	if got != "v0.12.1" || !IsValidReleaseTag(got) {
		t.Fatalf("multi-digit minor patch bump: got %q want v0.12.1", got)
	}

	// 5. Minor bump for feat commit resets patch to 0.
	runGit(t, dir, "tag", "v0.12.1")
	commitFile(t, dir, "a.txt", "4\n", "feat(ui): add light theme")
	got = runNextReleaseVersion(t, dir)
	if got != "v0.13.0" || !IsValidReleaseTag(got) {
		t.Fatalf("feat commit: got %q want v0.13.0", got)
	}

	// 6. Merge commit whose PR title (first body line) is feat(...) triggers minor bump even if child commit is wip.
	runGit(t, dir, "tag", "v0.13.0")
	runGit(t, dir, "checkout", "-b", "branch-feat")
	commitFile(t, dir, "b.txt", "branch\n", "wip adjustments")
	runGit(t, dir, "checkout", "main")
	commitFile(t, dir, "c.txt", "main\n", "docs: note")
	runGit(t, dir, "merge", "--no-ff", "branch-feat", "-m", "Merge pull request #99 from getledge/branch-feat\n\nfeat(api): add cursor info")
	got = runNextReleaseVersion(t, dir)
	if got != "v0.14.0" || !IsValidReleaseTag(got) {
		t.Fatalf("merge PR feat title: got %q want v0.14.0", got)
	}

	// 7. Non-feat merge commit with large (>64 KiB) body mentioning "feat:" only in later prose stays patch and does not SIGPIPE.
	runGit(t, dir, "tag", "v0.14.0")
	runGit(t, dir, "checkout", "-b", "branch-fix-large")
	commitFile(t, dir, "d.txt", "fix\n", "fix(server): handle nil body")
	runGit(t, dir, "checkout", "main")
	commitFile(t, dir, "e.txt", "main2\n", "docs: note 2")
	largeBody := "Merge pull request #100 from getledge/branch-fix-large\n\nfix(server): handle nil body\n\nfeat: mentioned only in prose\n" + strings.Repeat("padding line for >64KiB pipe buffer test\n", 2000)
	runGit(t, dir, "merge", "--no-ff", "branch-fix-large", "-m", largeBody)
	got = runNextReleaseVersion(t, dir)
	if got != "v0.14.1" || !IsValidReleaseTag(got) {
		t.Fatalf("large non-feat merge commit: got %q want v0.14.1", got)
	}

	// 8. Breaking conventional commit (fix!:) bumps minor.
	runGit(t, dir, "tag", "v0.14.1")
	commitFile(t, dir, "a.txt", "6\n", "fix(api)!: tighten cursor format")
	got = runNextReleaseVersion(t, dir)
	if got != "v0.15.0" || !IsValidReleaseTag(got) {
		t.Fatalf("breaking fix! commit: got %q want v0.15.0", got)
	}

	// 9. Re-running on an untagged older ancestor of LAST_TAG skips (never cuts a newer tag on older code).
	commitFile(t, dir, "a.txt", "7\n", "fix: untagged C1")
	olderSHA := runGit(t, dir, "rev-parse", "HEAD")
	commitFile(t, dir, "a.txt", "8\n", "fix: newer C2")
	runGit(t, dir, "tag", "v0.15.0")
	runGit(t, dir, "checkout", "--detach", olderSHA)
	if got := runNextReleaseVersion(t, dir); got != "" {
		t.Fatalf("older untagged ancestor of LAST_TAG: got %q want empty", got)
	}
}
