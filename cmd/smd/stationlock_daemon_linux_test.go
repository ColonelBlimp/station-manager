//go:build linux

package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	stderr "errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ColonelBlimp/station-manager/internal/stationlock"
)

/*
   W-0033 slice 1, step B: the daemon holds the station (criteria 1, 2, 5, 6, 7 and 8).

   Each case re-runs this test binary as `smd ARGS…` with a fully explicit environment (a
   temporary HOME and working folder, nothing of the caller's), so nothing here can reach a
   station's files. In "seam" mode the daemon stops once it holds its folders
   (afterStationLocked), before it persists config.json, opens a database or binds a port; an
   old build without the lock reaches the seam too, and so fails these tests without starting a
   daemon. Only the whole-run test starts a real daemon, on free loopback ports with the rig,
   FT8 and evidence capture off.
*/

const lockedMarker = "LOCK-HELPER: the daemon holds its folders"

// TestDaemonLockHelper is the subprocess body; it runs only when asked.
func TestDaemonLockHelper(t *testing.T) {
	raw := os.Getenv("SMD_LOCK_HELPER_ARGS")
	if raw == "" {
		t.Skip("the lock helper runs only as a subprocess")
	}
	var args []string
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		fmt.Fprintln(os.Stderr, "helper args:", err)
		os.Exit(99)
	}
	if os.Getenv("SMD_LOCK_HELPER_MODE") == "seam" {
		afterStationLocked = func() {
			fmt.Println(lockedMarker)
			os.Exit(0)
		}
	}
	if n, _ := strconv.Atoi(os.Getenv("SMD_LOCK_HELPER_PAUSE")); n > 0 {
		calls := 0
		stdin := bufio.NewReader(os.Stdin)
		stationLockHook = func(string) {
			if calls++; calls == n {
				fmt.Println("paused")
				_, _ = stdin.ReadString('\n')
			}
		}
	}
	os.Args = append([]string{"smd"}, args...)
	main()
	os.Exit(0)
}

type lockHelper struct {
	cmd            *exec.Cmd
	stdin          io.WriteCloser
	stdout         *bufio.Reader
	stderr         *strings.Builder
	rest           strings.Builder
	code           int
	waited         bool
	stdoutConsumed string
}

// startLockHelper starts `smd args…` in seam mode (or full when full is set), with workDir as
// SM_WORKING_DIR. pause > 0 pauses it before its pause-th lock call.
func startLockHelper(t *testing.T, workDir string, full bool, pause int, args ...string) *lockHelper {
	t.Helper()
	raw, _ := json.Marshal(args)
	mode := "seam"
	if full {
		mode = "full"
	}
	h := &lockHelper{stderr: &strings.Builder{}}
	h.cmd = exec.Command(os.Args[0], "-test.run=^TestDaemonLockHelper$", "-test.count=1")
	h.cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"SM_WORKING_DIR=" + workDir,
		"SMD_LOCK_HELPER_ARGS=" + string(raw),
		"SMD_LOCK_HELPER_MODE=" + mode,
		"SMD_LOCK_HELPER_PAUSE=" + strconv.Itoa(pause),
	}
	h.cmd.Dir = t.TempDir()
	h.cmd.Stderr = h.stderr
	var err error
	if h.stdin, err = h.cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	out, err := h.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	h.stdout = bufio.NewReader(out)
	if err := h.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !h.waited {
			_ = h.cmd.Process.Kill()
			_ = h.cmd.Wait()
		}
	})
	return h
}

// waitPaused reads the helper's first line, which must say it paused.
func (h *lockHelper) waitPaused(t *testing.T) {
	t.Helper()
	line, _ := h.stdout.ReadString('\n')
	if strings.TrimSpace(line) != "paused" {
		h.stdoutConsumed = line
		_ = h.stdin.Close()
		h.wait(t)
		t.Fatalf("the helper did not pause at its lock: stdout %q, stderr %q, exit %d", h.out(), h.stderr.String(), h.code)
	}
}

func (h *lockHelper) resume() { _, _ = io.WriteString(h.stdin, "\n") }

func (h *lockHelper) wait(t *testing.T) {
	t.Helper()
	rest, _ := io.ReadAll(h.stdout)
	h.rest.Write(rest)
	err := h.cmd.Wait()
	h.waited = true
	h.code = 0
	var ee *exec.ExitError
	if stderr.As(err, &ee) {
		h.code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("wait for the helper: %v", err)
	}
}

func (h *lockHelper) out() string { return h.stdoutConsumed + h.rest.String() }

// runLock runs `smd args…` in seam mode to its end.
func runLock(t *testing.T, workDir string, args ...string) (code int, stdout, stderrText string) {
	t.Helper()
	h := startLockHelper(t, workDir, false, 0, args...)
	_ = h.stdin.Close()
	h.wait(t)
	return h.code, h.out(), h.stderr.String()
}

// tree is a strict record of a folder: every entry's kind, mode, size, inode and content.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		desc := fmt.Sprintf("%v %d %d", fi.Mode(), fi.Size(), fi.Sys().(*syscall.Stat_t).Ino)
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			target, _ := os.Readlink(p)
			desc += " -> " + target
		case fi.Mode().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			desc += fmt.Sprintf(" %x", sha256.Sum256(b))
		case fi.IsDir():
			desc = fmt.Sprintf("%v dir %d", fi.Mode(), fi.Sys().(*syscall.Stat_t).Ino)
		}
		out[rel] = desc
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return out
}

func wantSameTree(t *testing.T, what string, before, after map[string]string) {
	t.Helper()
	if fmt.Sprint(before) != fmt.Sprint(after) {
		t.Fatalf("%s changed:\nbefore %v\nafter  %v", what, before, after)
	}
}

// wantOnlyANewLockFile allows the one exception to "untouched" (ADR 0105, second amendment): a
// lock file newly created at its exact path, empty and 0600. Every other entry, the folder's
// own included, is compared strictly.
func wantOnlyANewLockFile(t *testing.T, what, root string, before, after map[string]string) {
	t.Helper()
	if _, existed := before[stationlock.FileName]; existed {
		t.Fatalf("%s: the lock file existed before; nothing may change", what)
	}
	fi, err := os.Lstat(filepath.Join(root, stationlock.FileName))
	if err != nil {
		t.Fatalf("%s: no new lock file: %v", what, err)
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 || fi.Size() != 0 {
		t.Fatalf("%s: the new lock file is %v, %d bytes; want a regular, empty 0600 file", what, fi.Mode(), fi.Size())
	}
	rest := map[string]string{}
	for k, v := range after {
		if k != stationlock.FileName {
			rest[k] = v
		}
	}
	wantSameTree(t, what, before, rest)
}

func inUseWords(folder string) string {
	return "smd: station folder " + folder + " is in use. Wait for the other command to finish, or stop the daemon (smctl stop for the service), then retry. No station data changed.\n"
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func hold(t *testing.T, dir string) *stationlock.Lock {
	t.Helper()
	l, err := stationlock.Acquire(dir)
	if err != nil {
		t.Fatalf("hold %s: %v", dir, err)
	}
	t.Cleanup(l.Release)
	return l
}

func openedNames(paths []string) []string {
	var out []string
	for _, p := range paths {
		out = append(out, filepath.Base(p))
	}
	return out
}

// A second smd, with the config folder held, refuses before it reads config.json: a missing or
// malformed file gives the same refusal, nothing is seeded, and the folder is unchanged.
func TestDaemonLock_ASecondSmdIsRefusedBeforeItReadsConfig(t *testing.T) {
	for _, c := range []struct{ name, body string }{
		{"a valid config.json", `{"data_dir": "DATA"}`},
		{"no config.json", ""},
		{"a malformed config.json", `{"data_dir": `},
	} {
		t.Run(c.name, func(t *testing.T) {
			wd := t.TempDir()
			if c.body != "" {
				writeFile(t, filepath.Join(wd, "config.json"), strings.ReplaceAll(c.body, "DATA", wd))
			}
			hold(t, wd)
			before := tree(t, wd)
			w := watchOpens(t, wd)
			code, stdout, errText := runLock(t, wd)
			if code != ExitInUse || errText != inUseWords(wd) || strings.Contains(stdout, lockedMarker) {
				t.Fatalf("exit %d, stdout %q, stderr %q; want %d and exactly %q", code, stdout, errText, ExitInUse, inUseWords(wd))
			}
			// The watch is read first: recording the folder reads config.json.
			if slices.Contains(openedNames(w.opened(t)), "config.json") {
				t.Fatal("the refused smd opened config.json")
			}
			wantSameTree(t, "the held config folder", before, tree(t, wd))
		})
	}
}

// With only a shared data folder held, the second smd refuses after reading its config.json and
// before any write: config.json is not rewritten (it names no user agent, which a start would
// persist), and neither folder gains anything but the config folder's new lock file.
func TestDaemonLock_AHeldSharedDataFolderIsRefusedBeforeAnyWrite(t *testing.T) {
	cfgDir, dataDir, otherWD := t.TempDir(), t.TempDir(), t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.json")
	writeFile(t, cfgPath, `{"data_dir": "`+dataDir+`"}`)
	hold(t, dataDir)
	cfgBefore, dataBefore := tree(t, cfgDir), tree(t, dataDir)
	code, stdout, errText := runLock(t, otherWD, "--config", cfgPath)
	if code != ExitInUse || errText != inUseWords(dataDir) || strings.Contains(stdout, lockedMarker) {
		t.Fatalf("exit %d, stdout %q, stderr %q; want %d and exactly %q", code, stdout, errText, ExitInUse, inUseWords(dataDir))
	}
	wantOnlyANewLockFile(t, "the config folder", cfgDir, cfgBefore, tree(t, cfgDir))
	wantSameTree(t, "the held data folder", dataBefore, tree(t, dataDir))
	if got := tree(t, otherWD); len(got) != 1 {
		t.Fatalf("the unheld working folder gained %v", got)
	}
}

// A first run with the default path creates the folder, locks it, then seeds config.json.
func TestDaemonLock_AFirstRunCreatesTheFolderLocksItAndSeeds(t *testing.T) {
	wd := filepath.Join(t.TempDir(), "station")
	code, stdout, errText := runLock(t, wd)
	if code != 0 || !strings.Contains(stdout, lockedMarker) {
		t.Fatalf("exit %d, stdout %q, stderr %q; want the daemon to hold its folder", code, stdout, errText)
	}
	for _, name := range []string{stationlock.FileName, "config.json"} {
		if _, err := os.Lstat(filepath.Join(wd, name)); err != nil {
			t.Fatalf("the first run left no %s: %v", name, err)
		}
	}
}

// Two first runs on one absent default folder: A creates it and opens the new lock file, then
// pauses; B locks it; A refuses, leaves the folder in place, and never opens or seeds
// config.json. A third start succeeds once B is gone.
func TestDaemonLock_TwoFirstRunsOnOneAbsentFolder(t *testing.T) {
	wd := filepath.Join(t.TempDir(), "station")
	a := startLockHelper(t, wd, false, 1)
	a.waitPaused(t)
	w := watchOpens(t, wd)
	b := hold(t, wd)
	a.resume()
	a.wait(t)
	if a.code != ExitInUse || a.stderr.String() != inUseWords(wd) || strings.Contains(a.out(), lockedMarker) {
		t.Fatalf("A: exit %d, stdout %q, stderr %q; want %d and exactly %q", a.code, a.out(), a.stderr.String(), ExitInUse, inUseWords(wd))
	}
	if slices.Contains(openedNames(w.opened(t)), "config.json") {
		t.Fatal("A opened config.json")
	}
	if got := tree(t, wd); len(got) != 2 || got[stationlock.FileName] == "" {
		t.Fatalf("the folder holds %v; want only itself and the lock file", got)
	}
	b.Release()
	if code, stdout, errText := runLock(t, wd); code != 0 || !strings.Contains(stdout, lockedMarker) {
		t.Fatalf("after B: exit %d, stdout %q, stderr %q; want the daemon to hold its folder", code, stdout, errText)
	}
}

// An absent data folder is created and locked by the daemon; a first-use race on it ends with
// the loser refusing, the folder left in place, and nothing written there or to config.json.
func TestDaemonLock_AnAbsentDataFolder(t *testing.T) {
	t.Run("created and locked", func(t *testing.T) {
		cfgDir, dataDir := t.TempDir(), filepath.Join(t.TempDir(), "data")
		cfgPath := filepath.Join(cfgDir, "config.json")
		writeFile(t, cfgPath, `{"data_dir": "`+dataDir+`"}`)
		code, stdout, errText := runLock(t, t.TempDir(), "--config", cfgPath)
		if code != 0 || !strings.Contains(stdout, lockedMarker) {
			t.Fatalf("exit %d, stdout %q, stderr %q; want the daemon to hold its folders", code, stdout, errText)
		}
		if _, err := os.Lstat(filepath.Join(dataDir, stationlock.FileName)); err != nil {
			t.Fatalf("no lock file in the new data folder: %v", err)
		}
	})
	t.Run("a first-use race", func(t *testing.T) {
		cfgDir, dataDir := t.TempDir(), filepath.Join(t.TempDir(), "data")
		cfgPath := filepath.Join(cfgDir, "config.json")
		writeFile(t, cfgPath, `{"data_dir": "`+dataDir+`"}`)
		a := startLockHelper(t, t.TempDir(), false, 2, "--config", cfgPath)
		a.waitPaused(t)
		cfgBefore := tree(t, cfgDir)
		hold(t, dataDir)
		a.resume()
		a.wait(t)
		if a.code != ExitInUse || a.stderr.String() != inUseWords(dataDir) {
			t.Fatalf("A: exit %d, stdout %q, stderr %q; want %d and exactly %q", a.code, a.out(), a.stderr.String(), ExitInUse, inUseWords(dataDir))
		}
		if got := tree(t, dataDir); len(got) != 2 || got[stationlock.FileName] == "" {
			t.Fatalf("the data folder holds %v; want only itself and the lock file", got)
		}
		wantSameTree(t, "the config folder", cfgBefore, tree(t, cfgDir))
	})
}

// An unsafe lock file exits with its own code and words, and is left unchanged.
func TestDaemonLock_AnUnsafeLockFileExitsWithItsOwnCode(t *testing.T) {
	wd := t.TempDir()
	writeFile(t, filepath.Join(wd, "config.json"), `{"data_dir": "`+wd+`"}`)
	lockPath := filepath.Join(wd, stationlock.FileName)
	if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere"), lockPath); err != nil {
		t.Fatal(err)
	}
	before := tree(t, wd)
	code, stdout, errText := runLock(t, wd)
	want := "smd: the lock file " + lockPath + " cannot be used: it is a symbolic link. It was left unchanged; no station data changed.\n"
	if code != ExitUnsafeLock || errText != want || strings.Contains(stdout, lockedMarker) {
		t.Fatalf("exit %d, stdout %q, stderr %q; want %d and exactly %q", code, stdout, errText, ExitUnsafeLock, want)
	}
	wantSameTree(t, "the folder", before, tree(t, wd))
}

// A config folder reached through a symbolic link and a data_dir naming the real folder are
// one folder, locked once: the daemon does not refuse itself.
func TestDaemonLock_OneFolderByTwoPathsIsLockedOnce(t *testing.T) {
	real := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(real, "config.json"), `{"data_dir": "`+real+`"}`)
	code, stdout, errText := runLock(t, t.TempDir(), "--config", filepath.Join(alias, "config.json"))
	if code != 0 || !strings.Contains(stdout, lockedMarker) {
		t.Fatalf("exit %d, stdout %q, stderr %q; want the daemon to hold its folder once", code, stdout, errText)
	}
}

// Two stations with separate folders do not block each other.
func TestDaemonLock_TwoStationsDoNotBlockEachOther(t *testing.T) {
	other := t.TempDir()
	hold(t, other)
	wd := t.TempDir()
	writeFile(t, filepath.Join(wd, "config.json"), `{"data_dir": "`+wd+`"}`)
	if code, stdout, errText := runLock(t, wd); code != 0 || !strings.Contains(stdout, lockedMarker) {
		t.Fatalf("exit %d, stdout %q, stderr %q; want the daemon to hold its own station", code, stdout, errText)
	}
}

// A startup failure is written only into a folder the process holds: with --config in another
// folder, the default working folder is left as it was, not even given a log folder. A missing
// --config folder fails and creates nothing.
func TestDaemonLock_AStartupFailureWritesOnlyIntoAHeldFolder(t *testing.T) {
	t.Run("a malformed config.json in another folder", func(t *testing.T) {
		cfgDir, otherWD := t.TempDir(), t.TempDir()
		cfgPath := filepath.Join(cfgDir, "config.json")
		writeFile(t, cfgPath, `{"data_dir": `)
		before := tree(t, cfgDir)
		code, stdout, errText := runLock(t, otherWD, "--config", cfgPath)
		if code != ExitError || strings.Contains(stdout, lockedMarker) || !strings.HasPrefix(errText, "smd: ") {
			t.Fatalf("exit %d, stdout %q, stderr %q; want %d", code, stdout, errText, ExitError)
		}
		if got := tree(t, otherWD); len(got) != 1 {
			t.Fatalf("the unheld working folder gained %v", got)
		}
		wantOnlyANewLockFile(t, "the config folder", cfgDir, before, tree(t, cfgDir))
	})
	t.Run("a missing --config folder", func(t *testing.T) {
		absent := filepath.Join(t.TempDir(), "absent")
		otherWD := t.TempDir()
		code, stdout, errText := runLock(t, otherWD, "--config", filepath.Join(absent, "config.json"))
		if code != ExitError || strings.Contains(stdout, lockedMarker) || !strings.Contains(errText, filepath.Join(absent, "config.json")) {
			t.Fatalf("exit %d, stdout %q, stderr %q; want %d naming the missing config.json", code, stdout, errText, ExitError)
		}
		if _, err := os.Lstat(absent); !os.IsNotExist(err) {
			t.Fatalf("the missing folder was created (lstat: %v)", err)
		}
		if got := tree(t, otherWD); len(got) != 1 {
			t.Fatalf("the unheld working folder gained %v", got)
		}
	})
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

// The daemon holds the lock for its whole run, and its exit frees it. This starts a real smd, as
// scripts/smd_tools_smd_test.py does: a temporary folder, free loopback ports, a placeholder
// callsign, and the rig, FT8 and evidence capture off.
func TestDaemonLock_HeldForTheWholeRunAndFreedAtExit(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a real daemon")
	}
	wd := t.TempDir()
	appPort, browserPort := freePort(t), freePort(t)
	cfg := map[string]any{
		"version":         7,
		"socket_path":     fmt.Sprintf("127.0.0.1:%d", browserPort),
		"server":          map[string]any{"protocol": "tcp", "serve_spa": true, "app_port": appPort},
		"datastore":       map[string]any{"driver": "sqlite", "path": filepath.Join(wd, "db", "station-manager.db")},
		"setup_complete":  true,
		"logging_station": map[string]any{"station_callsign": "N0CALL"},
		"bridge":          map[string]any{"enabled": false},
		"ft8":             map[string]any{"enabled": false},
		"evidence":        map[string]any{"capture": false},
	}
	body, _ := json.Marshal(cfg)
	writeFile(t, filepath.Join(wd, "config.json"), string(body))
	h := startLockHelper(t, wd, true, 0)
	deadline := time.Now().Add(30 * time.Second)
	for {
		if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", appPort), 500*time.Millisecond); err == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the daemon did not listen within 30 s; stderr %q", h.stderr.String())
		}
		time.Sleep(200 * time.Millisecond)
	}
	var inUse *stationlock.InUseError
	if _, err := stationlock.Acquire(wd); !stderr.As(err, &inUse) {
		t.Fatalf("the running daemon does not hold its folder: %v", err)
	}
	if err := h.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	_ = h.stdin.Close()
	h.wait(t)
	if h.code != 0 {
		t.Fatalf("the daemon exited %d after SIGTERM; stderr %q", h.code, h.stderr.String())
	}
	hold(t, wd)
}

// exitFor maps a lock refusal to its own exit code and the ruled words, and anything else,
// a lock call that failed without contention included, to the generic code.
func TestExitFor(t *testing.T) {
	enolck := fmt.Errorf("locking: %w", syscall.ENOLCK)
	for _, c := range []struct {
		name, command string
		err           error
		code          int
		msg           string
	}{
		{"in use", "smd", &stationlock.InUseError{Dir: "/s"}, ExitInUse,
			"smd: station folder /s is in use. Wait for the other command to finish, or stop the daemon (smctl stop for the service), then retry. No station data changed."},
		{"in use, an offline command", "smd import", fmt.Errorf("wrapped: %w", &stationlock.InUseError{Dir: "/s"}), ExitInUse,
			"smd import: station folder /s is in use. Wait for the other command to finish, or stop the daemon (smctl stop for the service), then retry. No station data changed."},
		{"unsafe", "smd", &stationlock.UnsafeError{Path: "/s/.station.lock", Reason: "it has mode 0400, want 0600"}, ExitUnsafeLock,
			"smd: the lock file /s/.station.lock cannot be used: it has mode 0400, want 0600. It was left unchanged; no station data changed."},
		{"ENOLCK", "smd", enolck, ExitError, "smd: " + enolck.Error()},
		{"anything else", "smd", stderr.New("boom"), ExitError, "smd: boom"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if code, msg := exitFor(c.command, c.err); code != c.code || msg != c.msg {
				t.Fatalf("exitFor: %d %q; want %d %q", code, msg, c.code, c.msg)
			}
		})
	}
}
