// Package scripts holds tests for the git hooks and the history checker.
package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

const (
	goodEmail = "1234+alex@users.noreply.github.com"
	wordList  = "# made-up words, one per line\n\n  Zanzibar-Teapot  \nq+x.example.net\r\nback\\slash\"word\nlast word without newline"
	// The line numbers of the words above.
	teapotLine = "line(s) 3"
	dotLine    = "line(s) 4"
	slashLine  = "line(s) 5"
	lastLine   = "line(s) 6"
)

type repo struct {
	t    *testing.T
	dir  string
	list string
	env  map[string]string
}

func newRepo(t *testing.T) *repo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	r := &repo{t: t, dir: filepath.Join(root, "repo"), list: filepath.Join(root, "words")}
	r.write(r.list, wordList)

	// A stand-in for gitleaks keeps the test fast and independent of its rules.
	bin := filepath.Join(root, "bin")
	r.write(filepath.Join(bin, "gitleaks"), "#!/bin/sh\nexit ${FAKE_GITLEAKS_EXIT:-0}\n")

	// Built from scratch so that a developer's git settings, or running this
	// test from inside a git hook, cannot change the outcome.
	r.env = map[string]string{
		"PATH":                     bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME":                     root,
		"TMPDIR":                   root,
		"TZ":                       "UTC",
		"GIT_CONFIG_GLOBAL":        os.DevNull,
		"GIT_CONFIG_NOSYSTEM":      "1",
		"JELLYTTL_PRIVATE_STRINGS": r.list,
	}

	for _, name := range []string{
		".githooks/lib.sh", ".githooks/pre-commit", ".githooks/pre-merge-commit",
		".githooks/commit-msg", "scripts/check-history.sh",
	} {
		data, err := os.ReadFile(filepath.Join("..", name))
		if err != nil {
			t.Fatal(err)
		}
		r.write(filepath.Join(r.dir, name), string(data))
	}
	r.git("init", "-q", "-b", "main")
	r.git("config", "user.name", "alex")
	r.git("config", "user.email", goodEmail)
	r.git("config", "core.hooksPath", ".githooks")
	r.git("add", ".")
	r.git("commit", "-q", "-m", "first commit")
	return r
}

func (r *repo) write(path, content string) {
	r.t.Helper()
	if !filepath.IsAbs(path) {
		path = filepath.Join(r.dir, path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		r.t.Fatal(err)
	}
}

func (r *repo) run(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = r.dir
	for k, v := range r.env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (r *repo) git(args ...string) {
	r.t.Helper()
	if out, err := r.run("git", args...); err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// bypass commits without the hooks, to give the history check something to find.
func (r *repo) bypass(args ...string) {
	r.t.Helper()
	r.git(append([]string{"-c", "core.hooksPath=" + os.DevNull}, args...)...)
}

// blocked asserts failure, a message with every wanted part, and no leak.
func (r *repo) blocked(out string, err error, want ...string) {
	r.t.Helper()
	if err == nil {
		r.t.Fatalf("expected a failure, got success:\n%s", out)
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			r.t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
	r.noLeak(out)
}

func (r *repo) noLeak(out string) {
	r.t.Helper()
	for _, secret := range []string{"teapot", "q+x.example", "last word", "back\\", "surrounding"} {
		if strings.Contains(strings.ToLower(out), secret) {
			r.t.Errorf("output leaks %q:\n%s", secret, out)
		}
	}
}

func (r *repo) commit(args ...string) (string, error) {
	return r.run("git", append([]string{"commit", "-m", "a message"}, args...)...)
}

func (r *repo) history() (string, error) { return r.run("sh", "scripts/check-history.sh") }

func utf16le(s string) string {
	var b strings.Builder
	for _, u := range utf16.Encode([]rune(s)) {
		b.WriteByte(byte(u))
		b.WriteByte(byte(u >> 8))
	}
	return b.String()
}

func TestContentHits(t *testing.T) {
	tests := map[string]struct{ content, want string }{
		"text":               {"surrounding ZANZIBAR-teapot text\n", teapotLine},
		"pattern is literal": {"surrounding Q+X.example.net\n", dotLine},
		"last list line":     {"surrounding last word without newline", lastLine},
		"binary":             {"\x00\x01\xff\xfe\x00zanzibar-teapot\x00\x80\n", teapotLine},
		"utf-16":             {"\xff\xfe" + utf16le("surrounding\nzanzibar-teapot\n"), teapotLine},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			r.write("notes.dat", tc.content)
			r.git("add", ".")
			out, err := r.commit()
			r.blocked(out, err, "notes.dat", tc.want)

			r.bypass("commit", "-m", "x")
			out, err = r.history()
			r.blocked(out, err, "notes.dat", tc.want)
		})
	}

	t.Run("added to an existing binary file", func(t *testing.T) {
		r := newRepo(t)
		r.write("notes.dat", "\x00\x01\n")
		r.git("add", ".")
		r.git("commit", "-m", "x")
		r.write("notes.dat", "\x00\x01\n\x00\x02zanzibar-teapot\x00")
		r.git("add", ".")
		out, err := r.commit()
		r.blocked(out, err, "notes.dat", teapotLine)
	})
}

func TestFirstCommitIsChecked(t *testing.T) {
	r := newRepo(t)
	r.git("checkout", "-q", "--orphan", "fresh")
	r.write("notes.txt", "zanzibar-teapot")
	r.git("add", ".")
	out, err := r.commit()
	r.blocked(out, err, "notes.txt", teapotLine)
}

func TestFileNameHit(t *testing.T) {
	r := newRepo(t)
	r.write("docs/my zanzibar-teapot.md", "zanzibar-teapot\n")
	r.git("add", ".")
	out, err := r.commit()
	r.blocked(out, err, "name withheld", "in the file name", teapotLine)

	r.bypass("commit", "-m", "x")
	out, err = r.history()
	r.blocked(out, err, "name withheld", "in the file name", teapotLine)

	// Cleaning up must be possible, although history still has the problem.
	r.git("rm", "-q", "docs/my zanzibar-teapot.md")
	r.git("commit", "-m", "remove it")
	out, err = r.history()
	r.blocked(out, err, teapotLine)
}

func TestRemovingALineIsAllowed(t *testing.T) {
	r := newRepo(t)
	r.write("notes.txt", "one\nzanzibar-teapot\ntwo\n")
	r.git("add", ".")
	r.bypass("commit", "-m", "x")
	r.write("notes.txt", "one\ntwo\n")
	r.git("commit", "-a", "-m", "remove it")
}

func TestOddFileNames(t *testing.T) {
	r := newRepo(t)
	for _, name := range []string{"a\tb\"c\\d.txt", "-rf", "new\nline", "caf\u00e9 x"} {
		r.write(name, "zanzibar-teapot")
		r.git("add", "--", ".")
		out, err := r.commit()
		r.blocked(out, err, teapotLine)
		r.write(name, "harmless")
		r.git("add", "--", ".")
		r.git("commit", "-m", "x")
	}
}

func TestMessageHit(t *testing.T) {
	r := newRepo(t)
	out, err := r.run("git", "commit", "--allow-empty", "-m", "subject", "-m", "surrounding Zanzibar-Teapot")
	r.blocked(out, err, "commit message", teapotLine)

	r.bypass("commit", "--allow-empty", "-m", "surrounding Zanzibar-Teapot")
	out, err = r.history()
	r.blocked(out, err, "author, committer or message", teapotLine)
}

func TestIdentity(t *testing.T) {
	r := newRepo(t)
	empty := []string{"commit", "--allow-empty", "-m", "x"}

	out, err := r.run("git", append(empty, "--author=sam <sam@example.com>")...)
	r.blocked(out, err, "author email")
	if strings.Contains(out, "sam@example.com") || strings.Contains(out, "committer email") {
		t.Errorf("unexpected output:\n%s", out)
	}

	r.env["GIT_COMMITTER_EMAIL"] = "sam@users.noreply.github.com.example.com"
	out, err = r.run("git", empty...)
	r.blocked(out, err, "committer email")
	delete(r.env, "GIT_COMMITTER_EMAIL")

	r.env["TZ"] = "XYZ-3"
	out, err = r.run("git", empty...)
	r.blocked(out, err, "author timezone", "committer timezone")
	r.env["TZ"] = "UTC"

	out, err = r.run("git", append(empty, "--author=Zanzibar-Teapot <"+goodEmail+">")...)
	r.blocked(out, err, "author name or email", teapotLine)

	r.bypass(append(empty, "--author=Zanzibar-Teapot <"+goodEmail+">")...)
	out, err = r.history()
	r.blocked(out, err, teapotLine)
}

func TestMergeIsChecked(t *testing.T) {
	r := newRepo(t)
	r.git("checkout", "-q", "-b", "side")
	r.write("notes.txt", "zanzibar-teapot")
	r.git("add", ".")
	r.bypass("commit", "-m", "x")
	r.git("checkout", "-q", "main")
	r.git("commit", "--allow-empty", "-m", "x")
	out, err := r.run("git", "merge", "--no-edit", "side")
	r.blocked(out, err, "notes.txt", teapotLine)
}

func TestHistoryCoversRefs(t *testing.T) {
	tests := map[string]func(r *repo){
		"tag name":    func(r *repo) { r.git("tag", "zanzibar-teapot") },
		"tag message": func(r *repo) { r.git("tag", "-a", "v1", "-m", "zanzibar-teapot") },
		"nested tag": func(r *repo) {
			r.git("tag", "-a", "v1", "-m", "zanzibar-teapot")
			r.git("tag", "-a", "v2", "v1", "-m", "x")
			r.git("tag", "-d", "v1")
		},
		"tagged file": func(r *repo) { r.write("f", "zanzibar-teapot"); r.git("hash-object", "-w", "f"); r.tagBlob("f") },
		"branch name": func(r *repo) { r.git("branch", "zanzibar-teapot") },
		"unmerged branch": func(r *repo) {
			r.git("checkout", "-q", "-b", "side")
			r.write("f", "zanzibar-teapot")
			r.git("add", ".")
			r.bypass("commit", "-m", "x")
			r.git("checkout", "-q", "main")
		},
	}
	for name, setUp := range tests {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			setUp(r)
			out, err := r.history()
			r.blocked(out, err, teapotLine)
		})
	}
}

func (r *repo) tagBlob(file string) {
	r.t.Helper()
	id, err := r.run("git", "hash-object", file)
	if err != nil {
		r.t.Fatal(id)
	}
	r.git("tag", "blob", strings.TrimSpace(id))
}

func TestCleanCommitPasses(t *testing.T) {
	r := newRepo(t)
	r.write("notes.txt", "nothing to see\n")
	r.git("add", ".")
	if out, err := r.commit(); err != nil {
		t.Fatalf("clean commit blocked: %v\n%s", err, out)
	}
	r.git("tag", "-a", "v1", "-m", "first release")
	if out, err := r.history(); err != nil {
		t.Fatalf("clean history reported: %v\n%s", err, out)
	}
}

func TestLinkedWorktree(t *testing.T) {
	r := newRepo(t)
	r.git("worktree", "add", "-q", "../linked", "-b", "linked")
	r.dir = filepath.Join(filepath.Dir(r.dir), "linked")
	r.write("sub/notes.txt", "zanzibar-teapot")
	r.git("add", ".")
	// Also from a subdirectory, where relative paths are easy to get wrong.
	r.dir = filepath.Join(r.dir, "sub")
	out, err := r.commit()
	r.blocked(out, err, "sub/notes.txt", teapotLine)
}

func TestMissingListWarnsAndContinues(t *testing.T) {
	r := newRepo(t)
	delete(r.env, "JELLYTTL_PRIVATE_STRINGS") // The default path does not exist either.
	r.write("notes.txt", "zanzibar-teapot")
	r.git("add", ".")
	out, err := r.commit("--author=sam <sam@example.com>")
	if err != nil {
		t.Fatalf("contributor without a list was blocked: %v\n%s", err, out)
	}
	if !strings.Contains(out, "no private string list") {
		t.Errorf("no warning:\n%s", out)
	}
	if out, err := r.history(); err == nil {
		t.Errorf("history check without a list must not look like a pass:\n%s", out)
	}
}

func TestDefaultListPath(t *testing.T) {
	r := newRepo(t)
	delete(r.env, "JELLYTTL_PRIVATE_STRINGS")
	r.write(filepath.Join(r.env["HOME"], ".config/jellyttl-dev/private-strings"), wordList)
	r.write("notes.txt", "zanzibar-teapot")
	r.git("add", ".")
	out, err := r.commit()
	r.blocked(out, err, "notes.txt", teapotLine)
}

func TestListWithoutStringsFails(t *testing.T) {
	for name, list := range map[string]string{"empty": "", "blank lines": " \n\t\r\n", "comments": "\ufeff# one\n  # two\n"} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			dist := r.release("tool", "x")
			r.write(r.list, list)
			out, err := r.commit("--allow-empty")
			r.blocked(out, err, "has no strings")
			out, err = r.history()
			r.blocked(out, err, "has no strings")
			out, err = r.run("scripts/check-dist.sh", dist)
			r.blocked(out, err, "has no strings")
		})
	}
}

func TestUnreadableListFails(t *testing.T) {
	t.Run("directory", func(t *testing.T) {
		r := newRepo(t)
		r.env["JELLYTTL_PRIVATE_STRINGS"] = t.TempDir()
		out, err := r.commit("--allow-empty")
		r.blocked(out, err, "cannot be read")
	})
	t.Run("no permission", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root can read everything")
		}
		r := newRepo(t)
		if err := os.Chmod(r.list, 0); err != nil {
			t.Fatal(err)
		}
		out, err := r.commit("--allow-empty")
		r.blocked(out, err, "cannot be read")
	})
}

func TestGitleaksFailureBlocks(t *testing.T) {
	r := newRepo(t)
	r.env["FAKE_GITLEAKS_EXIT"] = "1"
	out, err := r.commit("--allow-empty")
	r.blocked(out, err, "gitleaks")
}

func TestFileNameThatGitWouldEscape(t *testing.T) {
	r := newRepo(t)
	r.write("Back\\Slash\"Word\n.txt", "harmless")
	r.git("add", ".")
	out, err := r.commit()
	r.blocked(out, err, "name withheld", slashLine)

	r.bypass("commit", "-m", "x")
	out, err = r.history()
	r.blocked(out, err, "name withheld", slashLine)
}

func TestFileNameCannotControlTheTerminal(t *testing.T) {
	r := newRepo(t)
	r.write("a\x1b[31m\nb", "zanzibar-teapot")
	r.git("add", ".")
	out, err := r.commit()
	r.blocked(out, err, "a?[31m?b", teapotLine)
	if strings.Contains(out, "\x1b") {
		t.Errorf("escape character printed: %q", out)
	}
}

func TestListEncodings(t *testing.T) {
	tests := map[string]struct{ list, want string }{
		"byte order mark": {"\ufeffzanzibar-teapot\n", "line(s) 1"},
		"cr only":         {"# comment\rother\rzanzibar-teapot\r", "line(s) 3"},
		"crlf":            {"# comment\r\n\r\nzanzibar-teapot\r\n", "line(s) 3"},
		"utf-16":          {"\xff\xfe" + utf16le("zanzibar-teapot\n"), "NUL"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			r.write(r.list, tc.list)
			r.write("notes.txt", "zanzibar-teapot")
			r.git("add", ".")
			out, err := r.commit()
			r.blocked(out, err, tc.want)
		})
	}
}

func TestHistoryChecksIdentity(t *testing.T) {
	const personal = "sam@example.com"
	tests := map[string]struct {
		env  map[string]string
		args []string
		want []string // Nothing means the history is clean.
	}{
		"author email":    {map[string]string{"GIT_AUTHOR_EMAIL": personal}, nil, []string{"author email"}},
		"committer email": {map[string]string{"GIT_COMMITTER_EMAIL": personal}, nil, []string{"committer email"}},
		"author timezone": {map[string]string{"GIT_AUTHOR_DATE": "1700000000 +0300"}, nil, []string{"author timezone"}},
		"committer timezone": {map[string]string{"GIT_COMMITTER_DATE": "1700000000 -0500"}, nil,
			[]string{"committer timezone"}},
		"tagger": {map[string]string{"GIT_COMMITTER_EMAIL": personal, "GIT_COMMITTER_DATE": "1700000000 +0300"},
			[]string{"tag", "-a", "v1", "-m", "x"}, []string{"tagger email", "tagger timezone"}},
		"github committer": {map[string]string{"GIT_COMMITTER_EMAIL": "noreply@github.com"}, nil, nil},
		"github as author": {map[string]string{"GIT_AUTHOR_EMAIL": "noreply@github.com"}, nil, []string{"author email"}},
		"github committer, other timezone": {map[string]string{
			"GIT_COMMITTER_EMAIL": "noreply@github.com", "GIT_COMMITTER_DATE": "1700000000 +0300",
		}, nil, []string{"committer timezone"}},
		"identity in the message only": {nil,
			[]string{"commit", "--allow-empty", "-m", "x", "-m", "author sam <sam@example.com> 1 +0300"}, nil},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			for k, v := range tc.env {
				r.env[k] = v
			}
			if tc.args == nil {
				tc.args = []string{"commit", "--allow-empty", "-m", "x"}
			}
			r.bypass(tc.args...)
			out, err := r.history()
			if tc.want == nil {
				if err != nil {
					t.Fatalf("clean history reported: %v\n%s", err, out)
				}
				return
			}
			r.blocked(out, err, tc.want...)
			if strings.Contains(out, personal) {
				t.Errorf("output has the address:\n%s", out)
			}
		})
	}
}

func TestHistoryRange(t *testing.T) {
	r := newRepo(t)
	r.env["GIT_COMMITTER_DATE"] = "1700000000 +0300"
	r.bypass("commit", "--allow-empty", "-m", "x")
	delete(r.env, "GIT_COMMITTER_DATE")
	r.git("commit", "--allow-empty", "-m", "x")

	check := func(args ...string) (string, error) {
		return r.run("sh", append([]string{"scripts/check-history.sh"}, args...)...)
	}
	out, err := check()
	r.blocked(out, err, "committer timezone")
	if out, err = check("HEAD~1..HEAD"); err != nil || !strings.Contains(out, "checked 1 commits") {
		t.Errorf("range that excludes the bad commit: %v\n%s", err, out)
	}
	out, err = check("HEAD~2..HEAD")
	r.blocked(out, err, "committer timezone")

	// A range that means nothing must not look like a clean result.
	for _, args := range [][]string{{""}, {"nope..HEAD"}, {"--max-count=0"}, {"HEAD", "HEAD"}} {
		if out, err := check(args...); err == nil {
			t.Errorf("%q was accepted:\n%s", args, out)
		}
	}

	// Refs are checked whatever the range.
	r.git("branch", "zanzibar-teapot")
	out, err = check("HEAD~1..HEAD")
	r.blocked(out, err, teapotLine)
}
