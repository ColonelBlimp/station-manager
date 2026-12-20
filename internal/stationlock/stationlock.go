// Package stationlock is the station-folder lock of ADR 0105 decision 6 and its three
// amendments (W-0033 slice 1, criteria 1, 5, 6 and 7).
//
// While one process holds a station's folders, no other process that takes the lock can work
// on them. Each folder holds one lock file, FileName. It is opened, created if missing, and then
// locked without waiting (flock LOCK_EX|LOCK_NB), in two steps as internal/desktopid does
// (question 12). The kernel frees the lock when its holder exits, however it exits, so a
// leftover file never blocks.
//
// No process removes or replaces a lock file, not even its holder: otherwise one process could
// still hold the old file while another created and locked a new one, and both would run.
//
// An existing lock file is checked before it is used, by the rules desktopid's creation lock
// applies (codex-054): opened without following a symbolic link, it must be a regular file
// owned by the running user with mode 0600. Anything else is refused and left unchanged, and so
// is a file the user cannot open for writing. A new file is never given a mode: a restrictive
// umask leaves it refused, and the operator removes it (ADR 0105, third amendment). Setting the
// mode after creating it would let another process see the wrong mode first, and refuse wrongly.
//
// The checks are desktopid's rules, not its code: that lock waits, and is private to its
// package, and three checks do not earn a shared package.
//
// The folder is opened once, and the lock file is made relative to it (openat), so the file
// locked and the folder recorded as held are always the same folder, however the path reaches
// it: "a/link/.." is the folder the kernel reaches, not the lexical clean filepath.Join would
// give (codex review of 592e74ba, P1).
//
// The folder is opened as a place only (O_PATH), so a folder its owner can write but not read
// (0300) is still locked (codex review of bf08ee4c, P2). The package is Linux-only, like the
// product (P3): syscall.Openat does not exist on macOS, where a cross-build of the tree already
// failed before this package (go.bug.st/serial's enumerator, measured at 78c21bd4), and nothing
// builds or ships for another system.
package stationlock

import (
	stderr "errors"
	"fmt"
	"os"
	"strings"
	"syscall"

	"github.com/ColonelBlimp/station-manager/internal/errors"
)

// FileName is the lock file kept in each locked folder. It is not station data: a backup
// never holds it and a restore never moves it (W-0033 criterion 7).
const FileName = ".station.lock"

// InUseError reports a folder another process holds. Only EWOULDBLOCK from the lock call
// means this (criterion 6).
type InUseError struct{ Dir string }

func (e *InUseError) Error() string { return "station folder " + e.Dir + " is in use" }

// UnsafeError reports a lock file that cannot be used. It was left unchanged.
type UnsafeError struct{ Path, Reason string }

func (e *UnsafeError) Error() string {
	return "the lock file " + e.Path + " cannot be used: " + e.Reason
}

// Lock is one folder's lock file: opened by Open, held once TryLock succeeds. The holder must
// keep the Lock reachable for as long as it holds the folder, since a collected *os.File is
// closed, and closing it frees the lock.
type Lock struct {
	dir  string
	path string
	f    *os.File
	dev  uint64 // the folder's identity, for Set.Holds
	ino  uint64
}

// Test seams: the lock call (to inject a failure such as ENOLCK) and the owner check.
var (
	flock      = syscall.Flock
	ownerOf    = statOwner
	currentUID = os.Geteuid
)

func statOwner(fi os.FileInfo) (int, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}

// oPath is Linux's O_PATH, which the syscall package does not define: 0x200000 on every Linux
// port Go builds (golang.org/x/sys/unix, zerrors_linux_*.go; only sparc64, not a Go port,
// differs). A folder opened with it is a place only: "Opening a file or directory with the
// O_PATH flag requires no permissions on the object itself", and the descriptor serves fstat
// (since Linux 3.6) and as openat's dirfd (open(2)).
const oPath = 0x200000

// Open opens dir's lock file, creating it owner-only if it is missing, and checks it. It does
// not lock it, and it never creates dir: a folder that does not exist is a generic failure, as
// is a missing lock file that cannot be created.
func Open(dir string) (*Lock, error) {
	const op errors.Op = "stationlock.Open"
	path := strings.TrimSuffix(dir, string(os.PathSeparator)) + string(os.PathSeparator) + FileName
	dfd, err := syscall.Open(dir, oPath|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, errors.New(op).WithErr(err).WithMsgf("opening the folder %s", dir)
	}
	defer func() { _ = syscall.Close(dfd) }()
	var folder syscall.Stat_t
	if err := syscall.Fstat(dfd, &folder); err != nil {
		return nil, errors.New(op).WithErr(err).WithMsgf("reading the folder %s", dir)
	}
	fd, err := syscall.Openat(dfd, FileName, syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		if reason := refusedOpen(dfd, err); reason != "" {
			return nil, &UnsafeError{Path: path, Reason: reason}
		}
		return nil, errors.New(op).WithErr(err).WithMsgf("opening the lock file %s", path)
	}
	f := os.NewFile(uintptr(fd), path)
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, errors.New(op).WithErr(err).WithMsgf("reading the lock file %s", path)
	}
	if reason := unsafeReason(fi); reason != "" {
		_ = f.Close()
		return nil, &UnsafeError{Path: path, Reason: reason}
	}
	return &Lock{dir: dir, path: path, f: f, dev: uint64(folder.Dev), ino: folder.Ino}, nil //nolint:unconvert // Dev is not uint64 on every architecture
}

// refusedOpen names what is wrong with an existing lock file that could not be opened in the
// folder dfd, or returns "" when the failure is not the file's: nothing is there (the folder
// cannot be written), or the error is another kind. With O_NOFOLLOW on a single name, ELOOP
// means the name is a symbolic link (open(2)). For a permission error it looks again, as a place
// only and without following (O_PATH|O_NOFOLLOW), to tell a file that is there from one that
// could not be created; the standard library has no fstatat. That look needs no permission on
// the file, only search permission on the folder, so if it fails too, nothing shows a file is
// there, and the failure stays generic: a folder its owner cannot search (0600) is not an unsafe
// lock file (codex-380, P2).
func refusedOpen(dfd int, openErr error) string {
	switch {
	case stderr.Is(openErr, syscall.ELOOP):
		return "it is a symbolic link"
	case stderr.Is(openErr, syscall.EISDIR), stderr.Is(openErr, syscall.ENXIO):
		return "it is not a regular file"
	case !stderr.Is(openErr, syscall.EACCES) && !stderr.Is(openErr, syscall.EPERM):
		return ""
	}
	cannotWrite := fmt.Sprintf("it cannot be opened for writing (%v)", openErr)
	fd, err := syscall.Openat(dfd, FileName, oPath|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return "" // nothing there, or the name cannot be looked up
	}
	defer func() { _ = syscall.Close(fd) }()
	var st syscall.Stat_t
	switch {
	case syscall.Fstat(fd, &st) != nil:
		return ""
	case st.Mode&syscall.S_IFMT == syscall.S_IFLNK:
		return "it is a symbolic link"
	case st.Mode&syscall.S_IFMT != syscall.S_IFREG:
		return "it is not a regular file"
	}
	return cannotWrite
}

// unsafeReason applies desktopid's checks to an opened lock file.
func unsafeReason(fi os.FileInfo) string {
	if !fi.Mode().IsRegular() {
		return "it is not a regular file"
	}
	if uid, ok := ownerOf(fi); !ok || uid != currentUID() {
		return fmt.Sprintf("it is owned by uid %d, not the running user (%d)", uid, currentUID())
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		return fmt.Sprintf("it has mode %04o, want 0600", perm)
	}
	return ""
}

// TryLock locks the opened file without waiting. On failure the file is closed, and left
// where it is: a new file stays, empty and 0600, though no one locked the folder.
func (l *Lock) TryLock() error {
	const op errors.Op = "stationlock.TryLock"
	err := flock(int(l.f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return nil
	}
	_ = l.f.Close()
	l.f = nil
	if stderr.Is(err, syscall.EWOULDBLOCK) {
		return &InUseError{Dir: l.dir}
	}
	return errors.New(op).WithErr(err).WithMsgf("locking %s", l.path)
}

// Acquire opens and locks dir's lock file: Open, then TryLock.
func Acquire(dir string) (*Lock, error) {
	l, err := Open(dir)
	if err != nil {
		return nil, err
	}
	if err := l.TryLock(); err != nil {
		return nil, err
	}
	return l, nil
}

// Release frees the folder. The lock file stays. Releasing twice is harmless.
func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	_ = flock(int(l.f.Fd()), syscall.LOCK_UN)
	_ = l.f.Close()
	l.f = nil
}

// Set is the folders one process holds: the config folder, and the data folder when it is
// another folder (criterion 1).
type Set struct{ locks []*Lock }

// Add records a held lock.
func (s *Set) Add(l *Lock) { s.locks = append(s.locks, l) }

// Holds reports whether dir, by any path to it, is a folder the set holds.
func (s *Set) Holds(dir string) bool {
	var st syscall.Stat_t
	if err := syscall.Stat(dir, &st); err != nil {
		return false
	}
	for _, l := range s.locks {
		if l.f != nil && l.dev == uint64(st.Dev) && l.ino == st.Ino { //nolint:unconvert // as in Open
			return true
		}
	}
	return false
}

// Release frees every folder the set holds.
func (s *Set) Release() {
	for _, l := range s.locks {
		l.Release()
	}
	s.locks = nil
}
