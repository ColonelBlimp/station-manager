//go:build linux

package main

import (
	"encoding/json"
	stderr "errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ColonelBlimp/station-manager/internal/config"
	"github.com/ColonelBlimp/station-manager/internal/forwarding/smcloud"
	"github.com/ColonelBlimp/station-manager/internal/stationlock"
	"github.com/ColonelBlimp/station-manager/internal/types"
)

/*
   W-0033 slice 1, step C: the offline commands (criteria 1, 3, 4 and 5).

   The harness is stationlock_daemon_linux_test.go's: each case re-runs this test binary as
   `smd ARGS…` with a fully explicit environment. Every config.json here names an SM Cloud
   account whose URL is a loopback recorder, so a command that contacted the cloud is seen and
   nothing leaves the machine. In seam mode a lock taker stops once it holds its folders; an old
   build, which takes no lock, runs on inside its temporary folders and fails the assertions.
*/

// cloudRecorder stands in for SM Cloud: it counts requests and answers each with a 500.
type cloudRecorder struct {
	srv  *httptest.Server
	hits atomic.Int32
}

func newCloudRecorder(t *testing.T) *cloudRecorder {
	t.Helper()
	c := &cloudRecorder{}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		c.hits.Add(1)
		http.Error(w, `{"code":"test","message":"recorder"}`, http.StatusInternalServerError)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

// offStation is a station whose config folder and data folder are separate, with an ADIF file in
// a third folder.
type offStation struct {
	cfgDir, dataDir, cfgPath, adifDir, adif string
	cloud                                   *cloudRecorder
}

func newOffStation(t *testing.T) *offStation {
	t.Helper()
	st := &offStation{cfgDir: t.TempDir(), dataDir: t.TempDir(), adifDir: t.TempDir(), cloud: newCloudRecorder(t)}
	st.cfgPath = filepath.Join(st.cfgDir, "config.json")
	writeOffConfig(t, st.cfgPath, st.dataDir, st.cloud.srv.URL)
	st.adif = filepath.Join(st.adifDir, "in.adi")
	writeFile(t, st.adif, "header\n<EOH>\n"+sampleRecord+"<EOR>\n")
	return st
}

func writeOffConfig(t *testing.T, path, dataDir, cloudURL string) {
	t.Helper()
	cfg := config.DefaultConfig(dataDir)
	cfg.DataDir = dataDir
	cfg.Logging.FileLogging = false
	creds, _ := json.Marshal(map[string]string{"url": cloudURL, "token": "offline-lock-test-token"})
	cfg.Forwarders = []types.ForwarderConfig{{Name: "smcloud", Type: smcloud.Type, Credentials: creds}}
	if _, err := config.WriteJSON(path, cfg); err != nil {
		t.Fatal(err)
	}
}

// offlineCommand is one offline command; args builds its argv, with --config only when cfgPath
// is not empty.
type offlineCommand struct {
	name, prefix string // the test name, and the command its refusal words name
	args         func(cfgPath, adif string) []string
}

func withConfig(head []string, cfgPath string, tail ...string) []string {
	out := slices.Clone(head)
	if cfgPath != "" {
		out = append(out, "--config", cfgPath)
	}
	return append(out, tail...)
}

// lockTakers are the commands that write station data (criterion 3).
var lockTakers = []offlineCommand{
	{"import", "smd import", func(c, a string) []string { return withConfig([]string{"import"}, c, a) }},
	{"restore", "smd restore", func(c, _ string) []string { return withConfig([]string{"restore"}, c) }},
	{"restore --dry-run", "smd restore", func(c, _ string) []string { return withConfig([]string{"restore"}, c, "--dry-run") }},
	{"provision", "smd provision", func(c, _ string) []string {
		return withConfig([]string{"provision"}, c, "--archive", prArchive, "--default-logbook", prLBB)
	}},
}

func wantRefusedInUse(t *testing.T, code int, stdout, errText, prefix, folder string) {
	t.Helper()
	if want := commandInUseWords(prefix, folder); code != ExitInUse || errText != want || strings.Contains(stdout, lockedMarker) {
		t.Fatalf("exit %d, stdout %q, stderr %q; want %d and exactly %q", code, stdout, errText, ExitInUse, want)
	}
}

func wantNotOpened(t *testing.T, w *openWatch, names ...string) {
	t.Helper()
	opened := openedNames(w.opened(t))
	for _, n := range names {
		if slices.Contains(opened, n) {
			t.Fatalf("%s was opened (opens seen: %v)", n, opened)
		}
	}
}

// With the config folder held, each lock taker refuses before it reads config.json or opens its
// ADIF file, contacts no one, and changes nothing; by --config and by the default path.
func TestOfflineLock_ABusyConfigFolderRefusesEachLockTaker(t *testing.T) {
	for _, c := range lockTakers {
		for _, explicit := range []bool{true, false} {
			t.Run(c.name+map[bool]string{true: ", --config", false: ", the default path"}[explicit], func(t *testing.T) {
				st := newOffStation(t)
				hold(t, st.cfgDir)
				cfgArg, wd := st.cfgPath, t.TempDir()
				if !explicit {
					cfgArg, wd = "", st.cfgDir
				}
				cfgBefore, dataBefore, adifBefore := tree(t, st.cfgDir), tree(t, st.dataDir), tree(t, st.adifDir)
				w := watchOpens(t, st.cfgDir, st.adifDir)
				code, stdout, errText := runLock(t, wd, c.args(cfgArg, st.adif)...)
				wantRefusedInUse(t, code, stdout, errText, c.prefix, st.cfgDir)
				wantNotOpened(t, w, "config.json", "in.adi")
				wantSameTree(t, "the held config folder", cfgBefore, tree(t, st.cfgDir))
				wantSameTree(t, "the data folder", dataBefore, tree(t, st.dataDir))
				wantSameTree(t, "the ADIF folder", adifBefore, tree(t, st.adifDir))
				if n := st.cloud.hits.Load(); n != 0 {
					t.Fatalf("SM Cloud was contacted %d time(s)", n)
				}
			})
		}
	}
}

// With only the data folder held, each lock taker refuses after reading config.json and before
// it opens its ADIF file or contacts anyone; the config folder gains only its new lock file.
func TestOfflineLock_ABusyDataFolderRefusesEachLockTaker(t *testing.T) {
	for _, c := range lockTakers {
		t.Run(c.name, func(t *testing.T) {
			st := newOffStation(t)
			hold(t, st.dataDir)
			cfgBefore, dataBefore := tree(t, st.cfgDir), tree(t, st.dataDir)
			w := watchOpens(t, st.adifDir)
			code, stdout, errText := runLock(t, t.TempDir(), c.args(st.cfgPath, st.adif)...)
			wantRefusedInUse(t, code, stdout, errText, c.prefix, st.dataDir)
			wantNotOpened(t, w, "in.adi")
			wantOnlyANewLockFile(t, "the config folder", st.cfgDir, cfgBefore, tree(t, st.cfgDir))
			wantSameTree(t, "the held data folder", dataBefore, tree(t, st.dataDir))
			if n := st.cloud.hits.Load(); n != 0 {
				t.Fatalf("SM Cloud was contacted %d time(s)", n)
			}
		})
	}
}

// The four read-only modes take no lock (criterion 4): beside a held station each runs on to
// its own work, and on a station nobody holds none creates a lock file.
func TestOfflineLock_ReadOnlyModesRunBesideABusyStation(t *testing.T) {
	for _, c := range []struct {
		name    string
		args    func(st *offStation) []string
		reached func(t *testing.T, st *offStation, code int, stdout, errText string)
	}{
		{"config-check", func(st *offStation) []string { return []string{"config-check", "--config", st.cfgPath} },
			func(t *testing.T, _ *offStation, code int, stdout, errText string) {
				if code != 0 {
					t.Fatalf("exit %d, stdout %q, stderr %q; want the check to pass", code, stdout, errText)
				}
			}},
		{"import --dry-run", func(st *offStation) []string { return []string{"import", "--config", st.cfgPath, "--dry-run", st.adif} },
			func(t *testing.T, _ *offStation, code int, stdout, errText string) {
				if code != 0 || !strings.Contains(stdout, "parses to 1 record(s)") {
					t.Fatalf("exit %d, stdout %q, stderr %q; want the file parsed", code, stdout, errText)
				}
			}},
		{"provision --list", func(st *offStation) []string { return []string{"provision", "--config", st.cfgPath, "--list"} },
			func(t *testing.T, st *offStation, code int, stdout, errText string) {
				if st.cloud.hits.Load() == 0 {
					t.Fatalf("exit %d, stdout %q, stderr %q; SM Cloud was never asked", code, stdout, errText)
				}
			}},
		{"provision --dry-run", func(st *offStation) []string {
			return []string{"provision", "--config", st.cfgPath, "--archive", prArchive, "--default-logbook", prLBB, "--dry-run"}
		}, func(t *testing.T, st *offStation, code int, stdout, errText string) {
			if st.cloud.hits.Load() == 0 {
				t.Fatalf("exit %d, stdout %q, stderr %q; SM Cloud was never asked", code, stdout, errText)
			}
		}},
	} {
		t.Run(c.name+", beside a held station", func(t *testing.T) {
			st := newOffStation(t)
			hold(t, st.cfgDir)
			hold(t, st.dataDir)
			code, stdout, errText := runLock(t, t.TempDir(), c.args(st)...)
			if code == ExitInUse || strings.Contains(errText, "is in use") {
				t.Fatalf("exit %d, stderr %q; a read-only mode was refused", code, errText)
			}
			c.reached(t, st, code, stdout, errText)
		})
		t.Run(c.name+", no lock file made", func(t *testing.T) {
			st := newOffStation(t)
			_, _, _ = runLock(t, t.TempDir(), c.args(st)...)
			for _, d := range []string{st.cfgDir, st.dataDir} {
				if _, err := os.Lstat(filepath.Join(d, stationlock.FileName)); !os.IsNotExist(err) {
					t.Fatalf("%s gained a lock file (%v)", d, err)
				}
			}
		})
	}
}

// import --dry-run needs no station at all: with no config folder it still parses its file, and
// creates nothing.
func TestOfflineLock_ADryRunImportNeedsNoStation(t *testing.T) {
	st := newOffStation(t)
	tmp := t.TempDir()
	code, stdout, errText := runLock(t, filepath.Join(tmp, "absent"), "import", "--dry-run", st.adif)
	if code != 0 || !strings.Contains(stdout, "parses to 1 record(s)") {
		t.Fatalf("exit %d, stdout %q, stderr %q; want the file parsed", code, stdout, errText)
	}
	if entries, _ := os.ReadDir(tmp); len(entries) != 0 {
		t.Fatalf("%v created", entries)
	}
}

// The config folder (question 9): a missing one is created by no lock taker, which reports the
// missing config.json and makes not even a lock file; an existing one without config.json is
// refused, naming the file, and keeps nothing but its new lock file. Nothing is seeded, by the
// default path or by --config, and the ADIF file is never opened.
func TestOfflineLock_NoConfigIsRefusedAndNothingIsSeeded(t *testing.T) {
	for _, c := range lockTakers {
		for _, explicit := range []bool{true, false} {
			how := map[bool]string{true: ", --config", false: ", the default path"}[explicit]
			args := func(dir string) (cfgArg, wd string) {
				if explicit {
					return filepath.Join(dir, "config.json"), filepath.Join(t.TempDir(), "elsewhere")
				}
				return "", dir
			}
			t.Run(c.name+", a missing folder"+how, func(t *testing.T) {
				st := newOffStation(t)
				tmp := t.TempDir()
				absent := filepath.Join(tmp, "absent")
				cfgArg, wd := args(absent)
				w := watchOpens(t, st.adifDir)
				code, stdout, errText := runLock(t, wd, c.args(cfgArg, st.adif)...)
				if code != ExitError || !strings.Contains(errText, filepath.Join(absent, "config.json")) || strings.Contains(stdout, lockedMarker) {
					t.Fatalf("exit %d, stdout %q, stderr %q; want %d naming %s", code, stdout, errText, ExitError, filepath.Join(absent, "config.json"))
				}
				wantNotOpened(t, w, "in.adi")
				if entries, _ := os.ReadDir(tmp); len(entries) != 0 {
					t.Fatalf("%v created; a missing config folder gets nothing", entries)
				}
			})
			t.Run(c.name+", a folder without config.json"+how, func(t *testing.T) {
				st := newOffStation(t)
				dir := t.TempDir()
				cfgArg, wd := args(dir)
				before := tree(t, dir)
				w := watchOpens(t, st.adifDir)
				code, stdout, errText := runLock(t, wd, c.args(cfgArg, st.adif)...)
				if code != ExitError || !strings.Contains(errText, filepath.Join(dir, "config.json")) || strings.Contains(stdout, lockedMarker) {
					t.Fatalf("exit %d, stdout %q, stderr %q; want %d naming %s", code, stdout, errText, ExitError, filepath.Join(dir, "config.json"))
				}
				wantNotOpened(t, w, "in.adi")
				wantOnlyANewLockFile(t, "the config folder", dir, before, tree(t, dir))
			})
		}
	}
}

// A config.json whose data folder does not exist: each lock taker refuses, naming the folder,
// and leaves it absent (question 11); the ADIF file is never opened and no one is contacted.
func TestOfflineLock_AnAbsentDataFolderIsRefused(t *testing.T) {
	for _, c := range lockTakers {
		t.Run(c.name, func(t *testing.T) {
			st := newOffStation(t)
			absent := filepath.Join(t.TempDir(), "data")
			writeOffConfig(t, st.cfgPath, absent, st.cloud.srv.URL)
			before := tree(t, st.cfgDir)
			w := watchOpens(t, st.adifDir)
			code, stdout, errText := runLock(t, t.TempDir(), c.args(st.cfgPath, st.adif)...)
			if code != ExitError || !strings.Contains(errText, absent) || !strings.Contains(errText, "only the daemon creates it") {
				t.Fatalf("exit %d, stdout %q, stderr %q; want %d naming %s", code, stdout, errText, ExitError, absent)
			}
			if _, err := os.Lstat(absent); !os.IsNotExist(err) {
				t.Fatalf("the data folder was created (%v)", err)
			}
			wantNotOpened(t, w, "in.adi")
			wantOnlyANewLockFile(t, "the config folder", st.cfgDir, before, tree(t, st.cfgDir))
			if n := st.cloud.hits.Load(); n != 0 {
				t.Fatalf("SM Cloud was contacted %d time(s)", n)
			}
		})
	}
}

// One offline command holds the station: every other lock taker and a starting daemon (the
// restart gap, criterion 5) are refused; once it exits, the daemon takes the station.
func TestOfflineLock_AnOfflineCommandExcludesTheOthersAndTheDaemon(t *testing.T) {
	st := newOffStation(t)
	a := startHelperIn(t, t.TempDir(), "hold", 0, "restore", "--config", st.cfgPath, "--dry-run")
	if line, _ := a.stdout.ReadString('\n'); strings.TrimSpace(line) != lockedMarker {
		a.stdoutConsumed = line
		_ = a.stdin.Close()
		a.wait(t)
		t.Fatalf("the holder did not hold: stdout %q, stderr %q, exit %d", a.out(), a.stderr.String(), a.code)
	}
	for _, c := range lockTakers {
		code, stdout, errText := runLock(t, t.TempDir(), c.args(st.cfgPath, st.adif)...)
		wantRefusedInUse(t, code, stdout, errText, c.prefix, st.cfgDir)
	}
	code, stdout, errText := runLock(t, t.TempDir(), "--config", st.cfgPath)
	wantRefusedInUse(t, code, stdout, errText, "smd", st.cfgDir)

	a.resume()
	a.wait(t)
	if a.code != 0 {
		t.Fatalf("the holder exited %d; stderr %q", a.code, a.stderr.String())
	}
	if code, stdout, errText := runLock(t, t.TempDir(), "--config", st.cfgPath); code != 0 || !strings.Contains(stdout, lockedMarker) {
		t.Fatalf("after the holder exited: exit %d, stdout %q, stderr %q; want the daemon to hold the station", code, stdout, errText)
	}
	if n := st.cloud.hits.Load(); n != 0 {
		t.Fatalf("SM Cloud was contacted %d time(s)", n)
	}
}

// A real import holds both folders while it reads its file, not only while it locks them, and
// frees them when it exits. The ADIF file is a FIFO: the import blocks reading it until the test
// has looked.
func TestOfflineLock_AnImportHoldsTheStationWhileItReadsItsFile(t *testing.T) {
	st := newOffStation(t)
	fifo := filepath.Join(st.adifDir, "pipe.adi")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	h := startHelperIn(t, t.TempDir(), "full", 0, "import", "--config", st.cfgPath, fifo)
	_ = h.stdin.Close()

	opened := make(chan *os.File, 1)
	go func() {
		f, err := os.OpenFile(fifo, os.O_WRONLY, 0) // returns once the import opens it to read
		if err != nil {
			close(opened)
			return
		}
		opened <- f
	}()
	var w *os.File
	select {
	case w = <-opened:
	case <-time.After(60 * time.Second):
		if r, err := os.OpenFile(fifo, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil { // free the writer
			defer func() { _ = r.Close() }()
		}
		h.wait(t)
		t.Fatalf("the import never opened its file: exit %d, stderr %q", h.code, h.stderr.String())
	}
	if w == nil {
		t.Fatal("opening the FIFO to write failed")
	}
	for _, d := range []string{st.cfgDir, st.dataDir} {
		l, err := stationlock.Acquire(d)
		var inUse *stationlock.InUseError
		if !stderr.As(err, &inUse) {
			if err == nil {
				l.Release()
			}
			_ = w.Close()
			h.wait(t)
			t.Fatalf("%s is not held while the import reads its file (Acquire: %v)", d, err)
		}
	}
	_, _ = w.WriteString("header\n<EOH>\n") // no records: the import stops there
	_ = w.Close()
	h.wait(t)
	if h.code != ExitError || !strings.Contains(h.stderr.String(), "contains no records") {
		t.Fatalf("exit %d, stderr %q; want the empty file refused", h.code, h.stderr.String())
	}
	for _, d := range []string{st.cfgDir, st.dataDir} {
		hold(t, d)
	}
}

// An unsafe lock file refuses an offline command with its own code and words, and is left
// unchanged.
func TestOfflineLock_AnUnsafeLockFileExitsWithItsOwnCode(t *testing.T) {
	st := newOffStation(t)
	lockPath := filepath.Join(st.cfgDir, stationlock.FileName)
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lockPath, 0o644); err != nil {
		t.Fatal(err)
	}
	before := tree(t, st.cfgDir)
	code, stdout, errText := runLock(t, t.TempDir(), "import", "--config", st.cfgPath, st.adif)
	want := "smd import: the lock file " + lockPath + " cannot be used: it has mode 0644, want 0600. It was left unchanged; no station data changed.\n"
	if code != ExitUnsafeLock || errText != want || strings.Contains(stdout, lockedMarker) {
		t.Fatalf("exit %d, stdout %q, stderr %q; want %d and exactly %q", code, stdout, errText, ExitUnsafeLock, want)
	}
	wantSameTree(t, "the config folder", before, tree(t, st.cfgDir))
}

// A relative path can name a third folder (codex-380, P1): with PWD naming the working folder
// through a symbolic link, filepath.Abs cleans against PWD's spelling, the kernel resolves the
// path as given from the physical folder, and filepath.Join cleans the relative spelling itself.
// Layout under one root: A/link -> B/sub, B/jump -> C/sub, each of A, B and C with a station
// folder; run in B/sub with PWD=A/link, so "../jump/../station" is A/station, C/station and
// B/station. It is refused as ambiguous, by data_dir and by --config, before the ADIF file is
// opened, and no station folder changes (W-0033 criterion 1, amended 2026-12-20).
func TestOfflineLock_ARelativePathThatNamesSeveralFoldersIsRefused(t *testing.T) {
	layout := func(t *testing.T) (root, cwd, pwd string) {
		root = t.TempDir()
		for _, d := range []string{"A/station", "B/sub", "B/station", "C/sub", "C/station"} {
			if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		for link, target := range map[string]string{"A/link": "B/sub", "B/jump": "C/sub"} {
			if err := os.Symlink(filepath.Join(root, target), filepath.Join(root, link)); err != nil {
				t.Fatal(err)
			}
		}
		return root, filepath.Join(root, "B", "sub"), filepath.Join(root, "A", "link")
	}
	const rel = "../jump/../station"
	stations := func(root string) []string {
		return []string{filepath.Join(root, "A", "station"), filepath.Join(root, "B", "station"), filepath.Join(root, "C", "station")}
	}
	check := func(t *testing.T, root string, run func() *lockHelper, w *openWatch) {
		t.Helper()
		var before []map[string]string
		for _, d := range stations(root) {
			before = append(before, tree(t, d))
		}
		h := run()
		_ = h.stdin.Close()
		h.wait(t)
		wantAmbiguous(t, h.code, h.out(), h.stderr.String(), rel)
		wantNotOpened(t, w, "in.adi")
		for i, d := range stations(root) {
			wantSameTree(t, d, before[i], tree(t, d))
		}
	}
	t.Run("data_dir", func(t *testing.T) {
		st := newOffStation(t)
		root, cwd, pwd := layout(t)
		writeOffConfig(t, st.cfgPath, rel, st.cloud.srv.URL)
		w := watchOpens(t, st.adifDir)
		check(t, root, func() *lockHelper {
			return startHelperAt(t, t.TempDir(), "seam", 0, cwd, pwd, "import", "--config", st.cfgPath, st.adif)
		}, w)
	})
	// Missing, "../jump/../new" would be made in C, B or A, by spelling; the daemon refuses it
	// before making any.
	t.Run("data_dir, missing, the daemon", func(t *testing.T) {
		st := newOffStation(t)
		root, cwd, pwd := layout(t)
		const missing = "../jump/../new"
		writeOffConfig(t, st.cfgPath, missing, st.cloud.srv.URL)
		before := tree(t, root)
		h := startHelperAt(t, t.TempDir(), "seam", 0, cwd, pwd, "--config", st.cfgPath)
		_ = h.stdin.Close()
		h.wait(t)
		wantAmbiguous(t, h.code, h.out(), h.stderr.String(), missing)
		wantSameTree(t, "the layout", before, tree(t, root))
	})
	// Two spellings reach two existing folders, and the third cannot be looked up: A/station is
	// a file, so A/station/data fails with ENOTDIR. The two folders found still make the path
	// ambiguous, for the daemon and for config-check, as data_dir and as --config's folder
	// (codex-384, P2).
	t.Run("a third spelling that cannot be looked up", func(t *testing.T) {
		const deeper = "../jump/../station/data"
		for _, role := range []string{"data_dir", "--config"} {
			for _, command := range []string{"smd", "config-check"} {
				t.Run(role+", "+command, func(t *testing.T) {
					st := newOffStation(t)
					root, cwd, pwd := layout(t)
					for _, d := range []string{"B/station/data", "C/station/data"} {
						if err := os.Mkdir(filepath.Join(root, d), 0o700); err != nil {
							t.Fatal(err)
						}
					}
					if err := os.Remove(filepath.Join(root, "A", "station")); err != nil {
						t.Fatal(err)
					}
					writeFile(t, filepath.Join(root, "A", "station"), "a file, not a folder")
					cfgArg := st.cfgPath
					if role == "data_dir" {
						writeOffConfig(t, st.cfgPath, deeper, st.cloud.srv.URL)
					} else {
						writeOffConfig(t, filepath.Join(root, "C", "station", "data", "config.json"), st.dataDir, st.cloud.srv.URL)
						cfgArg = deeper + "/config.json"
					}
					args := []string{"--config", cfgArg}
					if command == "config-check" {
						args = append([]string{"config-check"}, args...)
					}
					before := tree(t, root)
					h := startHelperAt(t, t.TempDir(), "seam", 0, cwd, pwd, args...)
					_ = h.stdin.Close()
					h.wait(t)
					wantAmbiguous(t, h.code, h.out(), h.stderr.String(), deeper)
					wantSameTree(t, "the layout", before, tree(t, root))
				})
			}
		}
	})
	// One spelling is found and the other cannot be looked up: "../x/data" from B/sub is B/x/data,
	// its own clean, while its absolute form under PWD=A/link is A/x/data, and A/x is a file. A
	// path some readings find and others do not is ambiguous, for the daemon and config-check.
	t.Run("a spelling found beside one that cannot be looked up", func(t *testing.T) {
		const rel = "../x/data"
		for _, command := range []string{"smd", "config-check"} {
			t.Run(command, func(t *testing.T) {
				st := newOffStation(t)
				root, cwd, pwd := layout(t)
				if err := os.MkdirAll(filepath.Join(root, "B", "x", "data"), 0o700); err != nil {
					t.Fatal(err)
				}
				writeFile(t, filepath.Join(root, "A", "x"), "a file, not a folder")
				writeOffConfig(t, st.cfgPath, rel, st.cloud.srv.URL)
				args := []string{"--config", st.cfgPath}
				if command == "config-check" {
					args = append([]string{"config-check"}, args...)
				}
				before := tree(t, root)
				h := startHelperAt(t, t.TempDir(), "seam", 0, cwd, pwd, args...)
				_ = h.stdin.Close()
				h.wait(t)
				wantAmbiguous(t, h.code, h.out(), h.stderr.String(), rel)
				wantSameTree(t, "the layout", before, tree(t, root))
			})
		}
	})
	t.Run("--config", func(t *testing.T) {
		st := newOffStation(t)
		root, cwd, pwd := layout(t)
		writeOffConfig(t, filepath.Join(root, "C", "station", "config.json"), st.dataDir, st.cloud.srv.URL)
		w := watchOpens(t, st.adifDir)
		check(t, root, func() *lockHelper {
			return startHelperAt(t, t.TempDir(), "seam", 0, cwd, pwd, "import", "--config", rel+"/config.json", st.adif)
		}, w)
	})
}

// config-check takes no lock, but reports a path that names more than one folder, as a start
// would refuse it: an ambiguous --config folder, an ambiguous data_dir, and a missing data_dir
// with a missing part followed by "..". A plain missing data_dir passes: the daemon makes it.
// Nothing is created.
func TestOfflineLock_ConfigCheckReportsAnAmbiguousPath(t *testing.T) {
	link := func(t *testing.T) (a, via string) {
		a, b := t.TempDir(), t.TempDir()
		if err := os.Mkdir(filepath.Join(b, "sub"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(b, "sub"), filepath.Join(a, "link")); err != nil {
			t.Fatal(err)
		}
		return a, filepath.Join(a, "link") + "/.."
	}
	t.Run("an ambiguous --config folder", func(t *testing.T) {
		_, via := link(t)
		writeOffConfig(t, via+"/config.json", t.TempDir(), "http://127.0.0.1:1")
		code, stdout, errText := runLock(t, t.TempDir(), "config-check", "--config", via+"/config.json")
		wantAmbiguous(t, code, stdout, errText, via)
	})
	t.Run("an ambiguous data_dir", func(t *testing.T) {
		_, via := link(t)
		cfgPath := filepath.Join(t.TempDir(), "config.json")
		writeOffConfig(t, cfgPath, via, "http://127.0.0.1:1")
		code, stdout, errText := runLock(t, t.TempDir(), "config-check", "--config", cfgPath)
		wantAmbiguous(t, code, stdout, errText, via)
	})
	t.Run("a missing data_dir with a missing part then ..", func(t *testing.T) {
		w := t.TempDir()
		cfgPath := filepath.Join(t.TempDir(), "config.json")
		bad := filepath.Join(w, "new") + "/../x"
		writeOffConfig(t, cfgPath, bad, "http://127.0.0.1:1")
		code, stdout, errText := runLock(t, t.TempDir(), "config-check", "--config", cfgPath)
		wantAmbiguous(t, code, stdout, errText, bad)
		if entries, _ := os.ReadDir(w); len(entries) != 0 {
			t.Fatalf("%v created", entries)
		}
	})
	// The same forbidden "new/.." where the clean spelling, W/F/data, fails because F is a file:
	// a walk that ends with missing names beside a lookup that fails is ambiguous, for the start
	// and for config-check, and nothing is made (codex-386, P2).
	for _, command := range []string{"smd", "config-check"} {
		t.Run("a missing part then .., the clean path through a file, "+command, func(t *testing.T) {
			w := t.TempDir()
			writeFile(t, filepath.Join(w, "F"), "a file, not a folder")
			cfgPath := filepath.Join(t.TempDir(), "config.json")
			bad := filepath.Join(w, "new") + "/../F/data"
			writeOffConfig(t, cfgPath, bad, "http://127.0.0.1:1")
			args := []string{"--config", cfgPath}
			if command == "config-check" {
				args = append([]string{"config-check"}, args...)
			}
			before := tree(t, w)
			code, stdout, errText := runLock(t, t.TempDir(), args...)
			wantAmbiguous(t, code, stdout, errText, bad)
			wantSameTree(t, "the folder", before, tree(t, w))
		})
	}
	t.Run("a plain missing data_dir passes", func(t *testing.T) {
		w := t.TempDir()
		cfgPath := filepath.Join(t.TempDir(), "config.json")
		writeOffConfig(t, cfgPath, filepath.Join(w, "new"), "http://127.0.0.1:1")
		code, stdout, errText := runLock(t, t.TempDir(), "config-check", "--config", cfgPath)
		if code != 0 || !strings.Contains(stdout, "config-check: passed") {
			t.Fatalf("exit %d, stdout %q, stderr %q; want a pass", code, stdout, errText)
		}
		if entries, _ := os.ReadDir(w); len(entries) != 0 {
			t.Fatalf("%v created", entries)
		}
	})
}

// A config.json that is a symbolic link is read from the folder its target is in, so that
// folder is locked too before it is read (codex-380, P2): with it held, a lock taker refuses
// without opening the file, by --config and by the default path, and the daemon as well.
func TestOfflineLock_ASymlinkedConfigLocksItsTargetsFolder(t *testing.T) {
	for _, c := range []struct {
		name     string
		explicit bool
		args     func(cfgPath, adif string) []string
		prefix   string
	}{
		{"import, --config", true, func(c, a string) []string { return []string{"import", "--config", c, a} }, "smd import"},
		{"import, the default path", false, func(_, a string) []string { return []string{"import", a} }, "smd import"},
		{"smd, the default path", false, func(string, string) []string { return nil }, "smd"},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := newOffStation(t)
			linkDir := t.TempDir()
			writeFile(t, st.cfgPath, `{"data_dir": `) // malformed: a read would say so
			link := filepath.Join(linkDir, "config.json")
			if err := os.Symlink(st.cfgPath, link); err != nil {
				t.Fatal(err)
			}
			hold(t, st.cfgDir)
			before := tree(t, st.cfgDir)
			w := watchOpens(t, st.cfgDir, st.adifDir)
			wd := t.TempDir()
			cfgArg := link
			if !c.explicit {
				wd, cfgArg = linkDir, ""
			}
			code, stdout, errText := runLock(t, wd, c.args(cfgArg, st.adif)...)
			wantRefusedInUse(t, code, stdout, errText, c.prefix, resolvedPath(t, st.cfgDir))
			wantNotOpened(t, w, "config.json", "in.adi")
			wantSameTree(t, "the held folder", before, tree(t, st.cfgDir))
		})
	}
}

// A --config folder that does not exist, or that only some spellings of its path find, gets
// nothing, not even a lock file in another folder its path names (codex-380, P2; codex-381,
// P3); for an offline command and for the daemon. A folder no spelling finds is a missing
// config file; the others are refused as naming more than one folder (W-0033 criterion 1,
// amended 2026-12-20):
//   - "X/missing/../custom.json": the path as given does not resolve; X, its lexical clean, does;
//   - "X/link/../sub2/custom.json" with X/link -> Y/sub: the kernel reaches Y/sub2, which exists,
//     and the lexical X/sub2 does not, or is a file.
func TestOfflineLock_AMissingConfigFolderLeavesNoLockFileElsewhere(t *testing.T) {
	layouts := []struct {
		name    string
		arrange func(t *testing.T) (cfgArg string, watched []string)
	}{
		{"every spelling missing", func(t *testing.T) (string, []string) {
			x := t.TempDir()
			return filepath.Join(x, "missing", "custom.json"), []string{x}
		}},
		{"the given path missing", func(t *testing.T) (string, []string) {
			x := t.TempDir()
			return filepath.Join(x, "missing") + "/../custom.json", []string{x}
		}},
		{"the lexical path missing", func(t *testing.T) (string, []string) {
			x, y := t.TempDir(), t.TempDir()
			for _, d := range []string{"sub", "sub2"} {
				if err := os.Mkdir(filepath.Join(y, d), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(filepath.Join(y, "sub"), filepath.Join(x, "link")); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(x, "link") + "/../sub2/custom.json", []string{filepath.Join(y, "sub2"), x}
		}},
		{"the lexical path a file", func(t *testing.T) (string, []string) {
			x, y := t.TempDir(), t.TempDir()
			for _, d := range []string{"sub", "sub2"} {
				if err := os.Mkdir(filepath.Join(y, d), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(filepath.Join(y, "sub"), filepath.Join(x, "link")); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(x, "sub2"), "a file, not a folder")
			return filepath.Join(x, "link") + "/../sub2/custom.json", []string{filepath.Join(y, "sub2"), x}
		}},
	}
	for _, c := range []struct {
		name string
		args func(cfgPath, adif string) []string
	}{
		{"import", func(c, a string) []string { return []string{"import", "--config", c, a} }},
		{"smd", func(c, _ string) []string { return []string{"--config", c} }},
	} {
		for _, l := range layouts {
			t.Run(c.name+", "+l.name, func(t *testing.T) {
				st := newOffStation(t)
				cfgArg, watched := l.arrange(t)
				code, stdout, errText := runLock(t, t.TempDir(), c.args(cfgArg, st.adif)...)
				if code != ExitError || strings.Contains(stdout, lockedMarker) {
					t.Fatalf("exit %d, stdout %q, stderr %q; want %d", code, stdout, errText, ExitError)
				}
				if l.name == "every spelling missing" {
					if !strings.Contains(errText, "reading config file") || strings.Contains(errText, ambiguousWords) {
						t.Fatalf("stderr %q; want a missing config file", errText)
					}
				} else if !strings.Contains(errText, ambiguousWords) {
					t.Fatalf("stderr %q; want the path refused as naming more than one folder", errText)
				}
				for _, d := range watched {
					if _, err := os.Lstat(filepath.Join(d, stationlock.FileName)); !os.IsNotExist(err) {
						t.Fatalf("a lock file was made in %s (%v)", d, err)
					}
				}
			})
		}
	}
}

// A config.json that is a symbolic link to a file that does not exist yet still leads into the
// folder the file would be in, and that folder is locked before config.json is read or seeded
// (codex-381, P1). With it held, the daemon and import refuse, and the link is left as it was:
// the daemon does not seed a file over it.
func TestOfflineLock_ADanglingConfigSymlinkLocksItsTargetsFolder(t *testing.T) {
	for _, c := range []struct {
		name     string
		explicit bool
		args     func(cfgPath, adif string) []string
		prefix   string
	}{
		{"smd, the default path", false, func(string, string) []string { return nil }, "smd"},
		{"import, the default path", false, func(_, a string) []string { return []string{"import", a} }, "smd import"},
		{"import, --config", true, func(c, a string) []string { return []string{"import", "--config", c, a} }, "smd import"},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := newOffStation(t)
			target := t.TempDir()
			linkDir := t.TempDir()
			link := filepath.Join(linkDir, "config.json")
			if err := os.Symlink(filepath.Join(target, "config.json"), link); err != nil {
				t.Fatal(err)
			}
			hold(t, target)
			before := tree(t, target)
			wd, cfgArg := t.TempDir(), link
			if !c.explicit {
				wd, cfgArg = linkDir, ""
			}
			code, stdout, errText := runLock(t, wd, c.args(cfgArg, st.adif)...)
			wantRefusedInUse(t, code, stdout, errText, c.prefix, resolvedPath(t, target))
			if got, err := os.Readlink(link); err != nil || got != filepath.Join(target, "config.json") {
				t.Fatalf("the link is now %q (%v); want it left as it was", got, err)
			}
			wantSameTree(t, "the held folder", before, tree(t, target))
		})
	}
}

// The link is followed under the lock, not before it (codex-381, P1). An import pauses before
// its first lock; then either the daemon of the link's target folder seeds config.json there
// and holds it, or the link, which led to a folder nobody holds, is pointed into a held folder.
// On resuming, the import refuses without opening the held folder's config.json.
func TestOfflineLock_AConfigSymlinkIsFollowedUnderTheLock(t *testing.T) {
	t.Run("the target seeded while the import waits", func(t *testing.T) {
		st := newOffStation(t)
		target, linkDir := t.TempDir(), t.TempDir()
		if err := os.Symlink(filepath.Join(target, "config.json"), filepath.Join(linkDir, "config.json")); err != nil {
			t.Fatal(err)
		}
		imp := startHelperIn(t, linkDir, "seam", 1, "import", st.adif)
		imp.waitPaused(t)
		d := startHelperIn(t, target, "hold", 0)
		if line, _ := d.stdout.ReadString('\n'); strings.TrimSpace(line) != lockedMarker {
			d.stdoutConsumed = line
			_ = d.stdin.Close()
			d.wait(t)
			t.Fatalf("the daemon did not hold its folder: stdout %q, stderr %q, exit %d", d.out(), d.stderr.String(), d.code)
		}
		if _, err := os.Stat(filepath.Join(target, "config.json")); err != nil {
			t.Fatalf("the daemon seeded no config.json: %v", err)
		}
		w := watchOpens(t, target)
		imp.resume()
		_ = imp.stdin.Close()
		imp.wait(t)
		wantRefusedInUse(t, imp.code, imp.out(), imp.stderr.String(), "smd import", resolvedPath(t, target))
		wantNotOpened(t, w, "config.json")
		d.resume()
		d.wait(t)
	})
	t.Run("the link retargeted while the import waits", func(t *testing.T) {
		st := newOffStation(t)
		free, linkDir := t.TempDir(), t.TempDir()
		writeOffConfig(t, filepath.Join(free, "config.json"), st.dataDir, st.cloud.srv.URL)
		link := filepath.Join(linkDir, "config.json")
		if err := os.Symlink(filepath.Join(free, "config.json"), link); err != nil {
			t.Fatal(err)
		}
		imp := startHelperIn(t, linkDir, "seam", 1, "import", st.adif)
		imp.waitPaused(t)
		hold(t, st.cfgDir)
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(st.cfgPath, link); err != nil {
			t.Fatal(err)
		}
		w := watchOpens(t, st.cfgDir)
		imp.resume()
		_ = imp.stdin.Close()
		imp.wait(t)
		wantRefusedInUse(t, imp.code, imp.out(), imp.stderr.String(), "smd import", resolvedPath(t, st.cfgDir))
		wantNotOpened(t, w, "config.json")
	})
}

// Every folder along a chain of links at config.json is locked before the next name is read
// (codex-382, P2): with A/config.json -> B/config.json -> C/config.json and C's file absent, an
// import through A pauses before its second lock; B's daemon seeds a regular file over B's link
// and exits, then starts again and holds B. On resuming, the import refuses without opening
// B's config.json.
func TestOfflineLock_EveryFolderAlongAConfigLinkChainIsLocked(t *testing.T) {
	st := newOffStation(t)
	a, b, c := t.TempDir(), t.TempDir(), t.TempDir()
	for link, target := range map[string]string{a: b, b: c} {
		if err := os.Symlink(filepath.Join(target, "config.json"), filepath.Join(link, "config.json")); err != nil {
			t.Fatal(err)
		}
	}
	imp := startHelperIn(t, a, "seam", 2, "import", st.adif)
	imp.waitPaused(t)
	if code, stdout, errText := runLock(t, b); code != 0 || !strings.Contains(stdout, lockedMarker) {
		t.Fatalf("B's first daemon: exit %d, stdout %q, stderr %q; want it to seed and hold", code, stdout, errText)
	}
	if fi, err := os.Lstat(filepath.Join(b, "config.json")); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("B's config.json is %v (%v); want the seeded regular file", fi, err)
	}
	d := startHelperIn(t, b, "hold", 0)
	if line, _ := d.stdout.ReadString('\n'); strings.TrimSpace(line) != lockedMarker {
		d.stdoutConsumed = line
		_ = d.stdin.Close()
		d.wait(t)
		t.Fatalf("B's daemon did not hold B: stdout %q, stderr %q, exit %d", d.out(), d.stderr.String(), d.code)
	}
	w := watchOpens(t, b)
	imp.resume()
	_ = imp.stdin.Close()
	imp.wait(t)
	wantRefusedInUse(t, imp.code, imp.out(), imp.stderr.String(), "smd import", resolvedPath(t, b))
	wantNotOpened(t, w, "config.json")
	d.resume()
	d.wait(t)
}

// readMarker is what the helper prints, with SMD_LOCK_HELPER_MARK_READ set, when it is about to
// read or seed config.json (beforeConfigRead).
const readMarker = "LOCK-HELPER: reading config"

// runMarked runs `smd args…` in seam mode with the read marker on, workDir as SM_WORKING_DIR.
func runMarked(t *testing.T, workDir string, args ...string) (code int, stdout, stderrText string) {
	t.Helper()
	h := startHelperEnv(t, workDir, "seam", 0, t.TempDir(), "", []string{"SMD_LOCK_HELPER_MARK_READ=1"}, args...)
	_ = h.stdin.Close()
	h.wait(t)
	return h.code, h.out(), h.stderr.String()
}

// linkRuns says how the daemon (default folder A) and an import (--config A/config.json) are
// run on a config folder A.
func linkRuns(a string) map[string]func(t *testing.T) (int, string, string) {
	cfg := filepath.Join(a, "config.json")
	return map[string]func(t *testing.T) (int, string, string){
		"smd": func(t *testing.T) (int, string, string) { return runMarked(t, a) },
		"import": func(t *testing.T) (int, string, string) {
			return runMarked(t, t.TempDir(), "import", "--config", cfg, filepath.Join(t.TempDir(), "in.adi"))
		},
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// A config.json link into a folder that does not exist is refused before config.json is read
// or seeded, at either hop, by the daemon's default start and by an import: exit 1, naming
// config.json and the link's target, with every link left as it was and nothing created
// (W-0033 criterion 1, amended 2026-12-21; codex-388). The default start used to replace the
// link with a fresh config.json. The read marker fires on the controls, so its absence means
// the refusal came first: a link into an existing folder with its file, and a link into an
// existing folder without its file, where the daemon still seeds in place of the link.
func TestOfflineLock_AConfigLinkIntoAMissingFolderIsRefusedAndKept(t *testing.T) {
	for _, hop := range []string{"first hop", "second hop"} {
		for _, command := range []string{"smd", "import"} {
			t.Run(hop+", "+command, func(t *testing.T) {
				root := t.TempDir()
				a, b, c := filepath.Join(root, "A"), filepath.Join(root, "B"), filepath.Join(root, "C")
				if err := os.Mkdir(a, 0o700); err != nil {
					t.Fatal(err)
				}
				links := map[string]string{filepath.Join(a, "config.json"): filepath.Join(b, "config.json")}
				missing, target := b, filepath.Join(b, "config.json")
				if hop == "second hop" {
					if err := os.Mkdir(b, 0o700); err != nil {
						t.Fatal(err)
					}
					links[filepath.Join(b, "config.json")] = filepath.Join(c, "config.json")
					missing, target = c, filepath.Join(c, "config.json")
				}
				for link, to := range links {
					symlink(t, to, link)
				}
				code, stdout, errText := linkRuns(a)[command](t)
				cfg := filepath.Join(a, "config.json")
				if code != ExitError || strings.Contains(stdout, readMarker) || strings.Contains(stdout, lockedMarker) ||
					!strings.Contains(errText, cfg) || !strings.Contains(errText, target) || !strings.Contains(errText, "left as it is") {
					t.Fatalf("exit %d, stdout %q, stderr %q; want %d before any read, naming %s and %s, the link left as it is", code, stdout, errText, ExitError, cfg, target)
				}
				for link, to := range links {
					if got, err := os.Readlink(link); err != nil || got != to {
						t.Fatalf("the link %s now reads %q (%v); want it left pointing to %s", link, got, err, to)
					}
				}
				if _, err := os.Lstat(missing); !os.IsNotExist(err) {
					t.Fatalf("%s was created (%v)", missing, err)
				}
			})
		}
	}
	for _, command := range []string{"smd", "import"} {
		t.Run("control, a link into a folder with its file, "+command, func(t *testing.T) {
			a, b := t.TempDir(), t.TempDir()
			writeOffConfig(t, filepath.Join(b, "config.json"), t.TempDir(), "http://127.0.0.1:1")
			symlink(t, filepath.Join(b, "config.json"), filepath.Join(a, "config.json"))
			code, stdout, errText := linkRuns(a)[command](t)
			if code != 0 || !strings.Contains(stdout, readMarker) || !strings.Contains(stdout, lockedMarker) {
				t.Fatalf("exit %d, stdout %q, stderr %q; want the read marker and the station held", code, stdout, errText)
			}
		})
	}
	t.Run("control, a link into a folder without its file, smd seeds in place of the link", func(t *testing.T) {
		a, b := t.TempDir(), t.TempDir()
		symlink(t, filepath.Join(b, "config.json"), filepath.Join(a, "config.json"))
		code, stdout, errText := linkRuns(a)["smd"](t)
		if code != 0 || !strings.Contains(stdout, readMarker) || !strings.Contains(stdout, lockedMarker) {
			t.Fatalf("exit %d, stdout %q, stderr %q; want the read marker and the station held", code, stdout, errText)
		}
		if fi, err := os.Lstat(filepath.Join(a, "config.json")); err != nil || !fi.Mode().IsRegular() {
			t.Fatalf("config.json is %v (%v); want the seeded file in place of the link", fi, err)
		}
		if _, err := os.Lstat(filepath.Join(b, stationlock.FileName)); err != nil {
			t.Fatalf("the link's folder was not locked: %v", err)
		}
	})
}

// A link the walk cannot follow, though the kernel can, is refused rather than skipped
// (codex-388, P2): A's link target is "../B/" then enough "./" that A's path plus the target
// passes the 4,096-byte limit, so the walk's lookup fails with ENAMETOOLONG, while the kernel
// resolves the target name by name, through B's link, to C's config, which another process
// holds. The daemon and an import must exit 1 without opening it. A short link to the same B
// gives exit 4, also without opening it: that tells a failed walk from a lock check.
func TestOfflineLock_ALinkTheWalkCannotFollowIsRefused(t *testing.T) {
	setup := func(t *testing.T, long bool) (a, c string) {
		root := t.TempDir()
		a, b, c := filepath.Join(root, "A"), filepath.Join(root, "B"), filepath.Join(root, "C")
		for _, d := range []string{a, b, c} {
			if err := os.Mkdir(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		writeOffConfig(t, filepath.Join(c, "config.json"), t.TempDir(), "http://127.0.0.1:1")
		symlink(t, filepath.Join(c, "config.json"), filepath.Join(b, "config.json"))
		target := "../B/config.json"
		if long {
			n := (4120-len(a)-len(target))/2 + 1
			target = "../B/" + strings.Repeat("./", n) + "config.json"
			if len(target) >= 4095 {
				t.Fatalf("the target is %d bytes; a link holds at most 4095", len(target))
			}
		}
		symlink(t, target, filepath.Join(a, "config.json"))
		hold(t, c)
		// The kernel reaches C's config through A's link; the walk's expanded name is too long.
		viaA, err1 := os.Stat(filepath.Join(a, "config.json"))
		atC, err2 := os.Stat(filepath.Join(c, "config.json"))
		if err1 != nil || err2 != nil || !os.SameFile(viaA, atC) {
			t.Fatalf("A's link does not reach C's config: %v, %v", err1, err2)
		}
		if _, err := os.Lstat(a + "/" + target); long != stderr.Is(err, syscall.ENAMETOOLONG) {
			t.Fatalf("the expanded lookup gave %v; want ENAMETOOLONG only for the long target", err)
		}
		return a, c
	}
	for _, command := range []string{"smd", "import"} {
		t.Run("long, "+command, func(t *testing.T) {
			a, c := setup(t, true)
			w := watchOpens(t, c)
			code, stdout, errText := linkRuns(a)[command](t)
			if code != ExitError || strings.Contains(stdout, readMarker) || !strings.Contains(errText, filepath.Join(a, "config.json")) {
				t.Fatalf("exit %d, stdout %q, stderr %q; want %d before any read, naming A's config.json", code, stdout, errText, ExitError)
			}
			wantNotOpened(t, w, "config.json")
		})
		t.Run("short, held, "+command, func(t *testing.T) {
			a, c := setup(t, false)
			w := watchOpens(t, c)
			code, stdout, errText := linkRuns(a)[command](t)
			if code != ExitInUse || strings.Contains(stdout, readMarker) {
				t.Fatalf("exit %d, stdout %q, stderr %q; want %d before any read", code, stdout, errText, ExitInUse)
			}
			wantNotOpened(t, w, "config.json")
		})
	}
}

// resolvedPath is p with the symbolic links in its path resolved: how a refusal names a folder
// reached through a config.json link, whose path the walk resolves before locking it. A TMPDIR
// that is itself a link makes the two spellings differ (codex-393).
func resolvedPath(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// resolvedTempDir is t.TempDir() resolved, for a test that counts the links a lookup follows
// (a TMPDIR that is a link adds one to each) or expects the resolved name of a folder.
func resolvedTempDir(t *testing.T) string {
	t.Helper()
	return resolvedPath(t, t.TempDir())
}

// linkChain makes a's config.json the first of files symbolic links, each in a, the last to
// the name end in a; the first folders of them reach the next name through a folder link
// (dN → .). The kernel counts every link it follows in one lookup, the folder links too.
func linkChain(t *testing.T, a string, files, folders int, end string) {
	t.Helper()
	names := []string{"config.json"}
	for i := 1; i < files; i++ {
		names = append(names, "l"+strconv.Itoa(i))
	}
	names = append(names, end)
	for i := range files {
		target := names[i+1]
		if i < folders {
			d := "d" + strconv.Itoa(i)
			symlink(t, ".", filepath.Join(a, d))
			target = d + "/" + target
		}
		symlink(t, target, filepath.Join(a, names[i]))
	}
}

// A config.json link the kernel cannot follow, a loop or more than 40 links in one lookup
// counting the folder links on its way (codex-390, P2), is refused before config.json is read,
// like any link the walk cannot follow (W-0033 criterion 1, amended 2026-12-21): exit 1,
// naming config.json, every link left as it was and nothing new in its folder but the lock
// file. The daemon used to read it, fail with ELOOP and write smd.log there. The walk's own 40
// steps end without a refusal on two of these: a link to itself, followed round its held
// folder, and 39 file links through two folder links. A last name that cannot be looked up is
// refused at any length, at 40 links too, where the walk's steps run out before it reaches that
// name (codex-391, P2). At the limit, 40 links of either kind still start, and 40 links to a
// missing file still seed.
func TestOfflineLock_AConfigLinkTheKernelCannotFollowIsRefused(t *testing.T) {
	tooLong := strings.Repeat("q", 256)
	refused := map[string]func(t *testing.T, a string){
		"a link to itself":                                       func(t *testing.T, a string) { symlink(t, "config.json", filepath.Join(a, "config.json")) },
		"41 file links":                                          func(t *testing.T, a string) { linkChain(t, a, 41, 0, "real.json") },
		"39 file links through 2 folder links":                   func(t *testing.T, a string) { linkChain(t, a, 39, 2, "real.json") },
		"39 file links to a name too long":                       func(t *testing.T, a string) { linkChain(t, a, 39, 0, tooLong) },
		"40 file links to a name too long":                       func(t *testing.T, a string) { linkChain(t, a, 40, 0, tooLong) },
		"39 file links through 1 folder link to a name too long": func(t *testing.T, a string) { linkChain(t, a, 39, 1, tooLong) },
	}
	// The overlong target the refusal must name, as the walk spells it from a: the last name
	// and not a link before it (codex-392).
	lastOf := map[string]string{
		"39 file links to a name too long":                       tooLong,
		"40 file links to a name too long":                       tooLong,
		"39 file links through 1 folder link to a name too long": "d0/" + tooLong,
	}
	for name, build := range refused {
		for _, command := range []string{"smd", "import"} {
			t.Run(name+", "+command, func(t *testing.T) {
				a := resolvedTempDir(t)
				build(t, a)
				writeOffConfig(t, filepath.Join(a, "real.json"), t.TempDir(), "http://127.0.0.1:1")
				before := tree(t, a)
				code, stdout, errText := linkRuns(a)[command](t)
				cfg := filepath.Join(a, "config.json")
				if code != ExitError || strings.Contains(stdout, readMarker) || strings.Contains(stdout, lockedMarker) ||
					!strings.Contains(errText, cfg) || !strings.Contains(errText, "left as it is") {
					t.Fatalf("exit %d, stdout %q, stderr %q; want %d before any read, naming %s, the link left as it is", code, stdout, errText, ExitError, cfg)
				}
				if rel, ok := lastOf[name]; ok {
					if want := "following its link to " + a + "/" + rel + " ("; !strings.Contains(errText, want) || !strings.Contains(errText, "file name too long") {
						t.Fatalf("stderr %q; want it to name the last target, %q, and the cause, file name too long", errText, want)
					}
				}
				wantOnlyANewLockFile(t, "the config folder", a, before, tree(t, a))
			})
		}
	}
	started := map[string]func(t *testing.T, a string){
		"40 file links":                       func(t *testing.T, a string) { linkChain(t, a, 40, 0, "real.json") },
		"39 file links through 1 folder link": func(t *testing.T, a string) { linkChain(t, a, 39, 1, "real.json") },
	}
	for name, build := range started {
		for _, command := range []string{"smd", "import"} {
			t.Run("control, "+name+", "+command, func(t *testing.T) {
				a := resolvedTempDir(t)
				build(t, a)
				writeOffConfig(t, filepath.Join(a, "real.json"), t.TempDir(), "http://127.0.0.1:1")
				code, stdout, errText := linkRuns(a)[command](t)
				if code != 0 || !strings.Contains(stdout, readMarker) || !strings.Contains(stdout, lockedMarker) {
					t.Fatalf("exit %d, stdout %q, stderr %q; want the read marker and the station held", code, stdout, errText)
				}
			})
		}
	}
	t.Run("control, 40 file links to a missing file, smd seeds in place of the link", func(t *testing.T) {
		a := resolvedTempDir(t)
		linkChain(t, a, 40, 0, "real.json")
		code, stdout, errText := linkRuns(a)["smd"](t)
		if code != 0 || !strings.Contains(stdout, readMarker) || !strings.Contains(stdout, lockedMarker) {
			t.Fatalf("exit %d, stdout %q, stderr %q; want the read marker and the station held", code, stdout, errText)
		}
		if fi, err := os.Lstat(filepath.Join(a, "config.json")); err != nil || !fi.Mode().IsRegular() {
			t.Fatalf("config.json is %v (%v); want the seeded file in place of the link", fi, err)
		}
	})
}

// A refusal on the way to config.json names what is known (codex-390): a config.json that
// cannot be looked up is not called a link; a link whose target's folder is a file names
// config.json and the target; and a lock refusal along a link keeps its own exit code (5 here;
// 4 in TestOfflineLock_ALinkTheWalkCannotFollowIsRefused) and words.
func TestOfflineLock_ARefusalOnTheWayToConfigNamesWhatIsKnown(t *testing.T) {
	runs := func(cfg string) map[string]func(t *testing.T) (int, string, string) {
		return map[string]func(t *testing.T) (int, string, string){
			"smd": func(t *testing.T) (int, string, string) { return runMarked(t, t.TempDir(), "--config", cfg) },
			"import": func(t *testing.T) (int, string, string) {
				return runMarked(t, t.TempDir(), "import", "--config", cfg, filepath.Join(t.TempDir(), "in.adi"))
			},
		}
	}
	for _, command := range []string{"smd", "import"} {
		t.Run("a name too long to look up, "+command, func(t *testing.T) {
			cfg := filepath.Join(t.TempDir(), strings.Repeat("x", 256))
			code, stdout, errText := runs(cfg)[command](t)
			// The exact words, not a search for "link", which the temporary path can hold
			// (codex-391, P3).
			want := map[string]string{"smd": "smd: smd.lock: ", "import": "smd: smd.import.lock: "}[command] +
				"reading config file " + cfg + ": lstat " + cfg + ": file name too long\n"
			if code != ExitError || strings.Contains(stdout, readMarker) || errText != want {
				t.Fatalf("exit %d, stdout %q, stderr %q; want %d before any read, and exactly %q", code, stdout, errText, ExitError, want)
			}
		})
		t.Run("a link through a file, "+command, func(t *testing.T) {
			a := t.TempDir()
			writeFile(t, filepath.Join(a, "file"), "")
			cfg, target := filepath.Join(a, "config.json"), filepath.Join(a, "file", "config.json")
			symlink(t, target, cfg)
			code, stdout, errText := runs(cfg)[command](t)
			if code != ExitError || strings.Contains(stdout, readMarker) || !strings.Contains(errText, cfg) ||
				!strings.Contains(errText, target) || !strings.Contains(errText, "not a directory") || !strings.Contains(errText, "left as it is") {
				t.Fatalf("exit %d, stdout %q, stderr %q; want %d before any read, naming %s, %s and the cause, the link left as it is", code, stdout, errText, ExitError, cfg, target)
			}
			if got, err := os.Readlink(cfg); err != nil || got != target {
				t.Fatalf("the link now reads %q (%v); want %s", got, err, target)
			}
		})
		t.Run("an unsafe lock file along the link, "+command, func(t *testing.T) {
			a, b := t.TempDir(), resolvedTempDir(t)
			writeOffConfig(t, filepath.Join(b, "config.json"), t.TempDir(), "http://127.0.0.1:1")
			cfg := filepath.Join(a, "config.json")
			symlink(t, filepath.Join(b, "config.json"), cfg)
			lockPath := filepath.Join(b, stationlock.FileName)
			symlink(t, filepath.Join(t.TempDir(), "elsewhere"), lockPath)
			prefix := "smd"
			if command == "import" {
				prefix = "smd import"
			}
			code, stdout, errText := runs(cfg)[command](t)
			want := prefix + ": the lock file " + lockPath + " cannot be used: it is a symbolic link. It was left unchanged; no station data changed.\n"
			if code != ExitUnsafeLock || errText != want || strings.Contains(stdout, readMarker) {
				t.Fatalf("exit %d, stdout %q, stderr %q; want %d and exactly %q", code, stdout, errText, ExitUnsafeLock, want)
			}
		})
	}
}
