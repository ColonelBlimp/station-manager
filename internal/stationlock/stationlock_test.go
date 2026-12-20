package stationlock

import (
	"bufio"
	stderr "errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The helper process: a test re-runs its own binary with these variables set, to hold a lock
// in another process (killed by the test) or to create one under another umask.
const (
	helperEnv    = "STATIONLOCK_TEST_HELPER"
	helperDirEnv = "STATIONLOCK_TEST_DIR"
	// helperProbeEnv names a sibling folder where the umask helper first creates a probe file
	// by plain open(2), so the test learns what the umask does there without trusting the code
	// under test (a default ACL would change it).
	helperProbeEnv = "STATIONLOCK_TEST_PROBE"
)

func TestMain(m *testing.M) {
	switch os.Getenv(helperEnv) {
	case "":
		os.Exit(m.Run())
	case "hold":
		l, err := Acquire(os.Getenv(helperDirEnv))
		if err != nil {
			fmt.Println("error:", err)
			os.Exit(1)
		}
		fmt.Println("held")
		time.Sleep(10 * time.Minute) // until the test kills it
		runtime.KeepAlive(l)         // a collected *os.File would close, and so free, the lock
		os.Exit(0)
	case "umask":
		syscall.Umask(0o200)
		probe, perr := os.OpenFile(filepath.Join(os.Getenv(helperProbeEnv), "probe"), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if perr != nil {
			fmt.Println("error: probe:", perr)
			os.Exit(0)
		}
		_ = probe.Close()
		_, err := Acquire(os.Getenv(helperDirEnv))
		var unsafe *UnsafeError
		switch {
		case stderr.As(err, &unsafe):
			fmt.Println("unsafe:", unsafe.Reason)
		case err != nil:
			fmt.Println("error:", err)
		default:
			fmt.Println("acquired")
		}
		os.Exit(0)
	}
}

// entry is what a test compares before and after a refusal: a lock file left as it was keeps
// its inode, size, mode and kind.
type entry struct {
	ino  uint64
	size int64
	mode os.FileMode
	link string
}

func snapshot(t *testing.T, path string) entry {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("lstat %s: %v", path, err)
	}
	e := entry{ino: fi.Sys().(*syscall.Stat_t).Ino, size: fi.Size(), mode: fi.Mode()}
	if fi.Mode()&os.ModeSymlink != 0 {
		e.link, _ = os.Readlink(path)
	}
	return e
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

func mustAcquire(t *testing.T, dir string) *Lock {
	t.Helper()
	l, err := Acquire(dir)
	if err != nil {
		t.Fatalf("Acquire(%s): %v", dir, err)
	}
	if l == nil {
		t.Fatalf("Acquire(%s) returned no lock and no error", dir)
	}
	t.Cleanup(l.Release)
	return l
}

func wantInUse(t *testing.T, err error, dir string) {
	t.Helper()
	var inUse *InUseError
	if !stderr.As(err, &inUse) {
		t.Fatalf("want an in-use refusal for %s, got %v", dir, err)
	}
	if inUse.Dir != dir {
		t.Fatalf("the refusal names %q, want %q", inUse.Dir, dir)
	}
}

func wantUnsafe(t *testing.T, err error, path, reason string) {
	t.Helper()
	var unsafe *UnsafeError
	if !stderr.As(err, &unsafe) {
		t.Fatalf("want an unsafe-lock-file refusal for %s, got %v", path, err)
	}
	var inUse *InUseError
	if stderr.As(err, &inUse) {
		t.Fatalf("an unsafe lock file must not read as in use: %v", err)
	}
	if unsafe.Path != path {
		t.Fatalf("the refusal names %q, want %q", unsafe.Path, path)
	}
	if !strings.Contains(unsafe.Reason, reason) {
		t.Fatalf("the reason %q does not say %q", unsafe.Reason, reason)
	}
}

func wantGeneric(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("want an error, got none")
	}
	var inUse *InUseError
	var unsafe *UnsafeError
	if stderr.As(err, &inUse) || stderr.As(err, &unsafe) {
		t.Fatalf("want a generic failure, not a refusal: %v", err)
	}
}

func TestAcquire_FirstUseCreatesOneEmptyOwnerOnlyFile(t *testing.T) {
	dir := t.TempDir()
	mustAcquire(t, dir)
	if got := names(t, dir); len(got) != 1 || got[0] != FileName {
		t.Fatalf("the folder holds %v, want only %s", got, FileName)
	}
	fi, err := os.Lstat(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 || fi.Size() != 0 {
		t.Fatalf("the lock file is %v, %d bytes; want a regular, empty 0600 file", fi.Mode(), fi.Size())
	}
}

func TestAcquire_ALeftoverLockFileIsUsedAsItIs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, path)
	mustAcquire(t, dir)
	if after := snapshot(t, path); after != before {
		t.Fatalf("the leftover lock file changed: %+v, then %+v", before, after)
	}
}

func TestAcquire_ASecondTakerIsRefusedAsInUseAndChangesNothing(t *testing.T) {
	dir := t.TempDir()
	mustAcquire(t, dir)
	path := filepath.Join(dir, FileName)
	before := snapshot(t, path)
	l, err := Acquire(dir)
	if l != nil {
		t.Fatal("a refused Acquire returned a lock")
	}
	wantInUse(t, err, dir)
	if after := snapshot(t, path); after != before {
		t.Fatalf("a refused taker changed the lock file: %+v, then %+v", before, after)
	}
}

func TestRelease_FreesTheFolderAndKeepsTheFile(t *testing.T) {
	dir := t.TempDir()
	l, err := Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, FileName)
	before := snapshot(t, path)
	l.Release()
	if after := snapshot(t, path); after != before {
		t.Fatalf("Release changed or replaced the lock file: %+v, then %+v", before, after)
	}
	mustAcquire(t, dir)
	if after := snapshot(t, path); after != before {
		t.Fatalf("the next taker replaced the lock file: %+v, then %+v", before, after)
	}
}

func TestAcquire_AKilledHolderFreesTheFolder(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), helperEnv+"=hold", helperDirEnv+"="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Killed and reaped however the test ends, or a failed assertion would leave it holding
	// the lock for its whole sleep (codex review of 592e74ba, P3). Both calls are harmless
	// after the kill below.
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	line, _ := bufio.NewReader(out).ReadString('\n')
	if strings.TrimSpace(line) != "held" {
		t.Fatalf("the helper did not take the lock: %q", line)
	}
	_, err = Acquire(dir)
	wantInUse(t, err, dir)
	path := filepath.Join(dir, FileName)
	before := snapshot(t, path)

	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	mustAcquire(t, dir)
	if after := snapshot(t, path); after != before {
		t.Fatalf("taking a dead holder's lock replaced the file: %+v, then %+v", before, after)
	}
}

func TestAcquire_RefusesAnUnsafeLockFileAndLeavesItUnchanged(t *testing.T) {
	cases := []struct {
		name   string
		reason string
		make   func(t *testing.T, path string)
	}{
		{"a symlink to an owner-only file", "symbolic link", func(t *testing.T, path string) {
			target := filepath.Join(t.TempDir(), "elsewhere")
			if err := os.WriteFile(target, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
		}},
		{"a dangling symlink", "symbolic link", func(t *testing.T, path string) {
			if err := os.Symlink(filepath.Join(t.TempDir(), "absent"), path); err != nil {
				t.Fatal(err)
			}
		}},
		{"a directory", "not a regular file", func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{"a FIFO", "not a regular file", func(t *testing.T, path string) {
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"a group-readable file", "mode 0644", func(t *testing.T, path string) {
			if err := os.WriteFile(path, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"a file the user cannot write", "cannot be opened for writing", func(t *testing.T, path string) {
			if os.Geteuid() == 0 {
				t.Skip("root opens a 0400 file for writing")
			}
			if err := os.WriteFile(path, nil, 0o400); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, FileName)
			tc.make(t, path)
			before := snapshot(t, path)
			l, err := Acquire(dir)
			if l != nil {
				t.Fatal("a refused Acquire returned a lock")
			}
			wantUnsafe(t, err, path, tc.reason)
			if after := snapshot(t, path); after != before {
				t.Fatalf("the refused lock file changed: %+v, then %+v", before, after)
			}
			if got := names(t, dir); len(got) != 1 {
				t.Fatalf("the folder holds %v, want only the refused lock file", got)
			}
		})
	}
}

func TestAcquire_RefusesALockFileOwnedByAnotherUser(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	saved := ownerOf
	ownerOf = func(fi os.FileInfo) (int, bool) { return currentUID() + 4242, true }
	t.Cleanup(func() { ownerOf = saved })
	before := snapshot(t, path)
	_, err := Acquire(dir)
	wantUnsafe(t, err, path, "owned by uid")
	if after := snapshot(t, path); after != before {
		t.Fatalf("the refused lock file changed: %+v, then %+v", before, after)
	}
}

func TestAcquire_NoLockFileAndAFolderTheUserCannotWrite(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a 0500 folder")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	_, err := Acquire(dir)
	wantGeneric(t, err)
	if got := names(t, dir); len(got) != 0 {
		t.Fatalf("the folder holds %v, want nothing", got)
	}
}

// A folder its owner can write and search but not read (0300) is still locked: the folder is
// opened only as a place (O_PATH), which needs no permission on it (codex review of bf08ee4c,
// P2). Both first use and a leftover file.
func TestAcquire_AFolderTheUserCannotReadIsLocked(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	for _, run := range []string{"first use", "a leftover file"} {
		l, err := Acquire(dir)
		if err != nil {
			t.Fatalf("%s: Acquire in a 0300 folder: %v", run, err)
		}
		_, err = Acquire(dir)
		wantInUse(t, err, dir)
		var held Set
		held.Add(l)
		if !held.Holds(dir) {
			t.Fatalf("%s: the set does not hold the folder it locked", run)
		}
		l.Release()
	}
	fi, err := os.Lstat(filepath.Join(dir, FileName))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the lock file: %v, %v; want 0600", fi, err)
	}
}

// A folder its owner cannot search (0600): no name in it can be looked up, so whether a lock
// file is there cannot be known, and the failure is generic, not an unsafe lock file, which the
// unit would not retry (codex-380, P2). Empty, and with a valid lock file in it.
func TestAcquire_AFolderTheUserCannotSearchIsAGenericFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root searches a 0600 folder")
	}
	for _, withFile := range []bool{false, true} {
		dir := t.TempDir()
		if withFile {
			if err := os.WriteFile(filepath.Join(dir, FileName), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chmod(dir, 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Acquire(dir)
		_ = os.Chmod(dir, 0o700)
		wantGeneric(t, err)
	}
}

func TestAcquire_AnAbsentFolderIsNotCreated(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "absent")
	_, err := Acquire(dir)
	wantGeneric(t, err)
	if _, serr := os.Lstat(dir); !os.IsNotExist(serr) {
		t.Fatalf("the absent folder was created (lstat: %v)", serr)
	}
}

func TestAcquire_ALockCallThatFailsWithoutContention(t *testing.T) {
	dir := t.TempDir()
	saved := flock
	flock = func(fd, how int) error { return syscall.ENOLCK }
	_, err := Acquire(dir)
	flock = saved
	wantGeneric(t, err)
	if !stderr.Is(err, syscall.ENOLCK) {
		t.Fatalf("the failure does not carry the actual error: %v", err)
	}
	path := filepath.Join(dir, FileName)
	fi, serr := os.Lstat(path)
	if serr != nil {
		t.Fatalf("the new lock file is not at its exact path: %v", serr)
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 || fi.Size() != 0 {
		t.Fatalf("the lock file left is %v, %d bytes; want a regular, empty 0600 file", fi.Mode(), fi.Size())
	}
	if got := names(t, dir); len(got) != 1 {
		t.Fatalf("the folder holds %v, want only the lock file", got)
	}
	mustAcquire(t, dir) // a later run takes it
}

func TestAcquire_ARestrictiveUmaskLeavesAFileEveryRunRefuses(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens a 0400 file for writing")
	}
	dir, probeDir := t.TempDir(), t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), helperEnv+"=umask", helperDirEnv+"="+dir, helperProbeEnv+"="+probeDir)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("the umask helper failed: %v", err)
	}
	probe, perr := os.Lstat(filepath.Join(probeDir, "probe"))
	if perr != nil {
		t.Fatalf("the umask helper made no probe: %v (it said %q)", perr, out)
	}
	if probe.Mode().Perm() != 0o400 {
		t.Skipf("open(2) under umask 0200 gave mode %04o, not 0400; a default ACL applies here", probe.Mode().Perm())
	}
	path := filepath.Join(dir, FileName)
	fi, serr := os.Lstat(path)
	if serr != nil {
		t.Fatalf("the umask helper left no lock file: %v (it said %q)", serr, out)
	}
	if fi.Mode().Perm() != 0o400 {
		t.Fatalf("the new lock file has mode %04o, want the 0400 the umask gives; the creator must not set its mode", fi.Mode().Perm())
	}
	if got := strings.TrimSpace(string(out)); !strings.HasPrefix(got, "unsafe:") || !strings.Contains(got, "mode 0400") {
		t.Fatalf("the creating run said %q, want an unsafe-lock-file refusal naming mode 0400", got)
	}
	before := snapshot(t, path)
	_, err = Acquire(dir)
	wantUnsafe(t, err, path, "cannot be opened for writing")
	after := snapshot(t, path)
	if after != before || after.size != 0 {
		t.Fatalf("the 0400 lock file changed: %+v, then %+v", before, after)
	}
}

func TestOpenThenTryLock_TheLoserOfAFirstUseRefusesAndTheFileStays(t *testing.T) {
	dir := t.TempDir()
	a, err := Open(dir) // A creates the file and pauses before locking
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, FileName)
	before := snapshot(t, path)
	b := mustAcquire(t, dir) // B locks it first
	wantInUse(t, a.TryLock(), dir)
	if after := snapshot(t, path); after != before {
		t.Fatalf("the race replaced the lock file: %+v, then %+v", before, after)
	}
	_, err = Acquire(dir) // a third contender
	wantInUse(t, err, dir)
	b.Release()
	mustAcquire(t, dir)
	if got := names(t, dir); len(got) != 1 {
		t.Fatalf("the folder holds %v, want one lock file", got)
	}
}

func TestAcquire_TwoIndependentFoldersDoNotBlockEachOther(t *testing.T) {
	mustAcquire(t, t.TempDir())
	mustAcquire(t, t.TempDir())
}

func TestSet_HoldsAFolderReachedByAnotherPath(t *testing.T) {
	dir := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	var s Set
	t.Cleanup(s.Release)
	l, err := Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Add(l)
	if !s.Holds(dir) || !s.Holds(alias) || !s.Holds(dir+"/.") {
		t.Fatal("the set does not hold its folder by every path to it")
	}
	if s.Holds(t.TempDir()) || s.Holds(filepath.Join(dir, "absent")) {
		t.Fatal("the set holds a folder it never locked")
	}
	s.Release()
	if s.Holds(dir) {
		t.Fatal("the set still holds its folder after Release")
	}
	mustAcquire(t, dir)
}

// A path is the folder the filesystem reaches, not its lexical clean. With /a/link pointing at
// /b/sub, "/a/link/.." is /b: the lock file must be made there, and /b held, or another process
// could lock /b while this one believed it held it (codex review of 592e74ba, P1).
func TestAcquire_LocksTheFolderAPathReachesThroughASymlinkAndDotDot(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	sub := filepath.Join(b, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(a, "link")
	if err := os.Symlink(sub, link); err != nil {
		t.Fatal(err)
	}
	via := link + string(os.PathSeparator) + ".." // not filepath.Join, which would clean it to a
	var s Set
	t.Cleanup(s.Release)
	l, err := Acquire(via)
	if err != nil {
		t.Fatalf("Acquire(%s): %v", via, err)
	}
	s.Add(l)
	if _, err := os.Lstat(filepath.Join(b, FileName)); err != nil {
		t.Fatalf("no lock file in the folder the path reaches: %v", err)
	}
	if got := names(t, a); len(got) != 1 || got[0] != "link" {
		t.Fatalf("the folder the path only names lexically holds %v, want only the link", got)
	}
	_, err = Acquire(b)
	wantInUse(t, err, b)
	if !s.Holds(b) || s.Holds(a) {
		t.Fatalf("the set holds b=%v, a=%v; want b only", s.Holds(b), s.Holds(a))
	}
}
