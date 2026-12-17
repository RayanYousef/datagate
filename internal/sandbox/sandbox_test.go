package sandbox

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// layout builds:
//
//	base/
//	  data/            <- the allowed folder
//	    inside.txt
//	    sub/
//	  data-other/      <- sibling whose name starts with "data"
//	    other.txt
//	  outside/
//	    secret.txt
type layout struct {
	base, data, sub, other, outside, secret string
	root                                    *Root
}

func newLayout(t *testing.T) *layout {
	t.Helper()
	base := t.TempDir()
	l := &layout{
		base:    base,
		data:    filepath.Join(base, "data"),
		sub:     filepath.Join(base, "data", "sub"),
		other:   filepath.Join(base, "data-other"),
		outside: filepath.Join(base, "outside"),
		secret:  filepath.Join(base, "outside", "secret.txt"),
	}
	for _, d := range []string{l.sub, l.other, l.outside} {
		must(t, os.MkdirAll(d, 0o755))
	}
	must(t, os.WriteFile(filepath.Join(l.data, "inside.txt"), []byte("in"), 0o644))
	must(t, os.WriteFile(filepath.Join(l.other, "other.txt"), []byte("other"), 0o644))
	must(t, os.WriteFile(l.secret, []byte("secret"), 0o644))
	r, err := NewRoot(l.data)
	must(t, err)
	l.root = r
	return l
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (l *layout) allow(t *testing.T, p string) string {
	t.Helper()
	got, err := l.root.Resolve(p)
	if err != nil {
		t.Fatalf("Resolve(%q) was denied, want allowed: %v", p, err)
	}
	if !l.root.Contains(got) {
		t.Fatalf("Resolve(%q) = %q, which is outside the folder", p, got)
	}
	return got
}

func (l *layout) deny(t *testing.T, p string) {
	t.Helper()
	if got, err := l.root.Resolve(p); err == nil {
		t.Fatalf("Resolve(%q) = %q, want denied", p, got)
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create symlinks here (on Windows, turn on Developer Mode): %v", err)
	}
}

func junction(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("junctions exist only on Windows")
	}
	out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		t.Fatalf("mklink /J failed: %v: %s", err, out)
	}
}

func TestAllowsPathsInsideTheFolder(t *testing.T) {
	l := newLayout(t)
	l.allow(t, filepath.Join(l.data, "inside.txt"))
	l.allow(t, l.data) // the folder itself
	l.allow(t, filepath.Join(l.data, "new.txt"))
	l.allow(t, filepath.Join(l.data, "a", "b", "c", "new.txt")) // missing parents
	l.allow(t, filepath.Join(l.sub, "..", "inside.txt"))        // ".." that stays inside
}

func TestRelativePathsStartAtTheFolder(t *testing.T) {
	l := newLayout(t)
	got := l.allow(t, "inside.txt")
	if !strings.EqualFold(filepath.Base(got), "inside.txt") || !l.root.Contains(got) {
		t.Fatalf("relative path resolved to %q", got)
	}
	l.allow(t, filepath.Join("sub", "new.txt"))
	l.allow(t, ".")
}

func TestDeniesDotDotEscapes(t *testing.T) {
	l := newLayout(t)
	l.deny(t, "..")
	l.deny(t, filepath.Join("..", "outside", "secret.txt"))
	l.deny(t, filepath.Join("sub", "..", "..", "outside", "secret.txt"))
	l.deny(t, filepath.Join(l.data, "..", "outside", "secret.txt"))
	l.deny(t, filepath.Join(l.sub, "missing", "..", "..", "..", "outside", "secret.txt"))
	l.deny(t, "../data-other/other.txt")
}

func TestDeniesAbsolutePathsOutside(t *testing.T) {
	l := newLayout(t)
	l.deny(t, l.secret)
	l.deny(t, l.outside)
	l.deny(t, l.base)
	l.deny(t, filepath.Join(l.outside, "new.txt"))
}

func TestDeniesSiblingWithSamePrefix(t *testing.T) {
	l := newLayout(t)
	l.deny(t, filepath.Join(l.other, "other.txt"))
	l.deny(t, filepath.Join(l.other, "new.txt"))
	l.deny(t, l.data+"-other")
}

func TestWindowsLetterCase(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("case-insensitive paths are a Windows rule")
	}
	l := newLayout(t)
	l.allow(t, strings.ToUpper(filepath.Join(l.data, "inside.txt")))
	l.allow(t, strings.ToLower(filepath.Join(l.data, "NEW-FILE.txt")))
	l.deny(t, strings.ToUpper(filepath.Join(l.other, "other.txt")))
	l.deny(t, strings.ToUpper(l.secret))

	// A folder configured in different case is the same folder.
	r, err := NewRoot(strings.ToUpper(l.data))
	must(t, err)
	if _, err := r.Resolve(filepath.Join(l.data, "inside.txt")); err != nil {
		t.Fatalf("folder configured in upper case denied a path inside it: %v", err)
	}
}

func TestDeniesWindowsSpecialPaths(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows path forms")
	}
	l := newLayout(t)
	vol := filepath.VolumeName(l.data) // like "C:"
	for _, p := range []string{
		vol + "outside",                    // drive-relative: depends on the current folder
		`\outside`, `/outside`,             // rooted on the current drive
		`\\.\` + l.secret,                  // device namespace
		`\\?\` + l.secret,                  // long-path namespace
		`\\?\` + filepath.Join(l.data, "inside.txt"),
		`\\.\pipe\something`,
		`\\.\PhysicalDrive0`,
		"CON", "NUL", "aux", filepath.Join("sub", "COM1"), filepath.Join(l.data, "LPT1"),
		filepath.Join(l.data, "inside.txt") + "::$DATA", // alternate data stream syntax
		filepath.Join(l.data, "inside.txt") + ":hidden",
		"inside.txt:hidden",
	} {
		l.deny(t, p)
	}
}

func TestDeniesEmptyAndNul(t *testing.T) {
	l := newLayout(t)
	l.deny(t, "")
	l.deny(t, "inside.txt\x00../../outside/secret.txt")
}

func TestJunctionToOutsideIsDenied(t *testing.T) {
	l := newLayout(t)
	link := filepath.Join(l.data, "escape")
	junction(t, l.outside, link)

	l.deny(t, link)                                        // the junction itself
	l.deny(t, filepath.Join(link, "secret.txt"))           // read through it
	l.deny(t, filepath.Join(link, "new.txt"))              // write a new file through it
	l.deny(t, filepath.Join(link, "x", "y", "new.txt"))    // create folders through it
	l.deny(t, filepath.Join("escape", "secret.txt"))       // relative
	l.deny(t, strings.ToUpper(filepath.Join(link, "secret.txt")))
}

func TestJunctionNestedDeeperIsDenied(t *testing.T) {
	l := newLayout(t)
	link := filepath.Join(l.sub, "deep-escape")
	junction(t, l.base, link) // points at the parent of the folder
	l.deny(t, filepath.Join(link, "outside", "secret.txt"))
	l.deny(t, filepath.Join(link, "data-other", "other.txt"))
	// Even a path that comes back into the folder is refused only if it
	// lands outside; one that lands inside is fine.
	l.allow(t, filepath.Join(link, "data", "inside.txt"))
}

func TestJunctionInsideTheFolderIsAllowed(t *testing.T) {
	l := newLayout(t)
	link := filepath.Join(l.data, "shortcut")
	junction(t, l.sub, link)
	got := l.allow(t, filepath.Join(link, "new.txt"))
	if !strings.EqualFold(got, filepath.Join(l.root.Real(), "sub", "new.txt")) {
		t.Fatalf("junction inside the folder resolved to %q", got)
	}
}

func TestFolderThatIsItselfAJunction(t *testing.T) {
	l := newLayout(t)
	link := filepath.Join(l.base, "data-link")
	junction(t, l.data, link)
	r, err := NewRoot(link)
	must(t, err)
	if _, err := r.Resolve(filepath.Join(link, "inside.txt")); err != nil {
		t.Fatalf("path through the folder's own junction denied: %v", err)
	}
	if _, err := r.Resolve(filepath.Join(l.data, "inside.txt")); err != nil {
		t.Fatalf("real path of the folder denied: %v", err)
	}
	if _, err := r.Resolve(filepath.Join(link, "..", "outside", "secret.txt")); err == nil {
		t.Fatal("escape next to the folder's junction allowed")
	}
}

func TestSymlinkFileToOutsideIsDenied(t *testing.T) {
	l := newLayout(t)
	link := filepath.Join(l.data, "secret-link.txt")
	symlink(t, l.secret, link)
	l.deny(t, link)
	l.deny(t, "secret-link.txt")
}

func TestSymlinkFolderToOutsideIsDenied(t *testing.T) {
	l := newLayout(t)
	link := filepath.Join(l.data, "outside-link")
	symlink(t, l.outside, link)
	l.deny(t, filepath.Join(link, "secret.txt"))
	l.deny(t, filepath.Join(link, "new.txt"))
}

func TestRelativeSymlinkToOutsideIsDenied(t *testing.T) {
	l := newLayout(t)
	link := filepath.Join(l.sub, "rel-link")
	symlink(t, filepath.Join("..", "..", "outside"), link)
	l.deny(t, filepath.Join(link, "secret.txt"))
}

func TestBrokenSymlinkIsDenied(t *testing.T) {
	l := newLayout(t)
	// Writing to this link would create base/outside/created-by-write.txt.
	link := filepath.Join(l.data, "dangling.txt")
	symlink(t, filepath.Join(l.outside, "created-by-write.txt"), link)
	l.deny(t, link)
	l.deny(t, filepath.Join(link, "child.txt"))

	// Broken even when the target would be inside: still refused, because
	// the target can change after the check.
	link2 := filepath.Join(l.data, "dangling-inside.txt")
	symlink(t, filepath.Join(l.data, "not-yet.txt"), link2)
	l.deny(t, link2)
}

func TestSymlinkInsideTheFolderIsAllowed(t *testing.T) {
	l := newLayout(t)
	link := filepath.Join(l.data, "inside-link.txt")
	symlink(t, filepath.Join(l.data, "inside.txt"), link)
	got := l.allow(t, link)
	if !strings.EqualFold(filepath.Base(got), "inside.txt") {
		t.Fatalf("symlink resolved to %q, want the real file", got)
	}
}

func TestNewRootRejectsBadFolders(t *testing.T) {
	l := newLayout(t)
	for _, dir := range []string{"", "   ", filepath.Join(l.data, "inside.txt"), filepath.Join(l.base, "missing")} {
		if _, err := NewRoot(dir); err == nil {
			t.Errorf("NewRoot(%q) succeeded, want error", dir)
		}
	}
}

func TestOutsideErrorIsRecognisable(t *testing.T) {
	l := newLayout(t)
	_, err := l.root.Resolve(l.secret)
	if !errors.Is(err, ErrOutside) {
		t.Fatalf("got %v, want ErrOutside", err)
	}
}
