package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// release makes a folder like the one that a release publishes, with content in
// a file inside the archive.
func (r *repo) release(name, content string) string {
	r.t.Helper()
	data, err := os.ReadFile("check-dist.sh")
	if err != nil {
		r.t.Fatal(err)
	}
	r.write("scripts/check-dist.sh", string(data))
	dist := r.t.TempDir()
	r.write(filepath.Join(dist, "files", name), content)
	for _, args := range [][]string{
		{"tar", "-czf", "tool.tar.gz", "-C", "files", "."},
		{"sh", "-c", "sha256sum tool.tar.gz >checksums.txt"},
	} {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dist
		if out, err := cmd.CombinedOutput(); err != nil {
			r.t.Skipf("cannot make an archive here: %v\n%s", err, out)
		}
	}
	return dist
}

func TestCheckDist(t *testing.T) {
	for what, tc := range map[string]struct{ name, content, want string }{
		"clean":               {"tool", "/Users/Me/x and example.net", ""},
		"private string":      {"tool", "\x00\x01zanzibar-TEAPOT\x00", teapotLine},
		"private file name":   {"zanzibar-teapot", "Zanzibar-Teapot", "name withheld"},
		"home folder":         {"tool", "\x00/home/alex/src/main.go\x00", "tool: has a path"},
		"home folder on Mac":  {"tool", "/Users/alex/src/main.go", "tool: has a path"},
		"home folder Windows": {"tool", `C:\Users\alex\main.go`, "tool: has a path"},
	} {
		t.Run(what, func(t *testing.T) {
			r := newRepo(t)
			out, err := r.run("scripts/check-dist.sh", r.release(tc.name, tc.content))
			if tc.want != "" {
				r.blocked(out, err, tc.want)
			} else if err != nil || !strings.Contains(out, "nothing found") {
				t.Errorf("%v\n%s", err, out)
			}
		})
	}
}

func TestCheckDistCannotCheck(t *testing.T) {
	r := newRepo(t)
	dist := r.release("tool", "Zanzibar-Teapot")
	r.env["JELLYTTL_PRIVATE_STRINGS"] = filepath.Join(dist, "missing")
	out, err := r.run("scripts/check-dist.sh", dist)
	r.blocked(out, err, "nothing was checked")
	if out, err := r.run("scripts/check-dist.sh", "--paths-only", dist); err != nil || !strings.Contains(out, "local paths only") {
		t.Errorf("%v\n%s", err, out)
	}
	if err := os.Remove(filepath.Join(dist, "tool.tar.gz")); err != nil {
		t.Fatal(err)
	}
	out, err = r.run("scripts/check-dist.sh", "--paths-only", dist)
	r.blocked(out, err, "is missing")
}

func TestCheckDistNeedsGoToWork(t *testing.T) {
	r := newRepo(t)
	dist := r.release("tool", "x")
	bin, _, _ := strings.Cut(r.env["PATH"], string(os.PathListSeparator))
	r.write(filepath.Join(bin, "go"), "#!/bin/sh\nexit 1\n")
	out, err := r.run("scripts/check-dist.sh", dist)
	r.blocked(out, err, "go env failed")
}
