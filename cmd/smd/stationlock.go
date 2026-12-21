package main

import (
	stderr "errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/ColonelBlimp/station-manager/internal/config"
	"github.com/ColonelBlimp/station-manager/internal/errors"
	"github.com/ColonelBlimp/station-manager/internal/stationlock"
	"github.com/ColonelBlimp/station-manager/internal/utils"
)

// Exit codes of a lock refusal (W-0033 criterion 8; ADR 0105, second amendment). The service
// unit names both in RestartPreventExitStatus, so a refused start is not retried, and smctl
// tells them apart. A lock call that fails for any other reason exits ExitError.
const (
	ExitInUse      = 4
	ExitUnsafeLock = 5
)

// stationLockHook runs between opening a folder's lock file and locking it: a seam for the
// first-use race tests (question 12).
var stationLockHook = func(dir string) {}

// stationHeld is the folders this process holds, once run has locked them; nil before, and in
// every process that takes no lock. logStartupFailure writes only into one of them.
var stationHeld *stationlock.Set

// spellingHook runs at two points of reading a folder's path (oneFolder): stage "failed" after a
// lookup of p finds nothing, and "walked" after the spelling p is walked. A seam so a test lets
// another process make the folder in between (codex-384 and codex-385, P2).
var spellingHook = func(stage, p string) {}

// beforeConfigRead runs when the daemon or an offline command, holding its config folder and the
// folders along a config.json link, is about to read (or, on a first run, seed) config.json: a
// seam so a test sees whether it got that far (codex-388).
var beforeConfigRead = func() {}

// afterStationLocked runs once the daemon or an offline command holds its folders, before it
// writes anything: a seam so a test stops the process there.
var afterStationLocked = func() {}

// lockFolder takes dir's lock without waiting, unless held already holds that folder by
// another path (criterion 1).
func lockFolder(held *stationlock.Set, dir string) error {
	if held.Holds(dir) {
		return nil
	}
	l, err := stationlock.Open(dir)
	if err != nil {
		return err
	}
	stationLockHook(dir)
	if err := l.TryLock(); err != nil {
		return err
	}
	held.Add(l)
	return nil
}

// errAmbiguous refuses a path whose spellings name more than one folder (W-0033 criterion 1,
// amended 2026-12-20); its words end the refusal of a start, an offline command and config-check
// alike.
var errAmbiguous = stderr.New(`names more than one folder (through a symbolic link, ".." or the working folder's spelling); give an unambiguous absolute path`)

// oneFolder checks that the path p to a folder names one folder however it is read, and says
// whether that folder exists. The daemon and the offline commands read a path three ways: as
// given, which the kernel resolves through a symbolic link before any ".."; its lexical clean,
// which filepath.Join gives (the archive paths join data_dir as it stands); and its absolute
// form, which utils.WorkingDir and later readers use, cleaned against the working folder's own
// spelling ($PWD when it names the working folder). Each distinct spelling is read once.
//
// Another start may make the folder while the spellings are read one by one, so a disagreement
// is read again while missing parts keep appearing, and stands only when nothing more appeared
// (codex-384, P2): two starts on one new folder then contend at the lock, which decides between
// them. Each new reading needs a missing part to have appeared since the last, so it ends.
func oneFolder(p string) (exists bool, err error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return false, err
	}
	forms := []string{p}
	for _, f := range []string{filepath.Clean(p), abs} {
		if !slices.Contains(forms, f) {
			forms = append(forms, f)
		}
	}
	last := -1
	for {
		exists, missing, err := judge(forms)
		if err != errAmbiguous || missing == 0 || (last >= 0 && missing >= last) {
			return exists, err
		}
		last = missing
	}
}

// judge reads each spelling once, and says whether they agree. They agree when every one names
// one existing folder, by identity, so ordinary aliases pass; or when every one is missing, with
// one folder as its longest existing part and the same missing names after it. The lexical clean
// has no ".." among those names, so none of them is "..": a missing part followed by ".." is
// refused before anything is made. No symbolic link can lie in a part that does not exist yet,
// so the folder os.MkdirAll makes is then one folder however it is read, and new. Spellings that
// disagree are ambiguous, and so is one that cannot be looked up beside one that finds a folder,
// or beside a walk that ends with missing names ("new/../F/data" walks to its working folder,
// where its clean W/F/data fails on the file F): a proven conflict outranks a lookup error
// (codex-384, P2; codex-386, P2). Making a folder that can be searched never makes a lookup fail,
// so an ordinary first-use race does not reach this; one made without search permission (an
// unusual umask) turns lookups through it into permission errors, and the reading after that sees
// every spelling fail and reports the error (codex-387). One that finds a file is not a folder,
// however the others fail: "F/" fails where F is a file (codex-385, P3). missing counts the
// missing names over all the spellings.
func judge(forms []string) (exists bool, missing int, err error) {
	var found, absent *spelling
	failed := 0
	var firstErr error
	conflict := false
	for _, f := range forms {
		r, err := missingPart(f)
		spellingHook("walked", f)
		switch {
		case err != nil:
			failed++
			if firstErr == nil {
				firstErr = err
			}
		case r.found:
			if found == nil {
				found = &r
			} else if !os.SameFile(found.fi, r.fi) {
				conflict = true
			}
		default:
			missing += len(r.names)
			if absent == nil {
				absent = &r
			} else if !os.SameFile(absent.fi, r.fi) || !slices.Equal(absent.names, r.names) {
				conflict = true
			}
		}
	}
	switch {
	case conflict, found != nil && absent != nil, failed > 0 && (absent != nil || found != nil && found.fi.IsDir()):
		return false, missing, errAmbiguous
	case found != nil && !found.fi.IsDir():
		return false, missing, syscall.ENOTDIR
	case found != nil:
		return true, missing, nil
	case failed > 0:
		return false, missing, firstErr
	}
	if !absent.fi.IsDir() {
		return false, missing, syscall.ENOTDIR
	}
	return false, missing, nil
}

// spelling is what missingPart found for one spelling of a path: the path itself (found), or its
// longest existing part and the names after it that do not exist, at least one.
type spelling struct {
	fi    os.FileInfo
	names []string
	found bool
}

// missingPart splits a path, as os.MkdirAll does (os/path.go, Go 1.26.2: it "scan[s] backward
// until finding a path separator", without cleaning), into its longest existing part and the
// names after it. A name with no separator has the working folder before it: "data" is "." and
// "data" (codex-383, P2). "" and "." name nothing new and are dropped.
func missingPart(p string) (spelling, error) {
	sep := string(os.PathSeparator)
	var names []string
	for {
		fi, err := os.Stat(p)
		if err == nil {
			// Found after dropping only "" and ".", it is the folder asked for: one that another
			// process made between the two lookups (codex-385, P2).
			return spelling{fi: fi, names: names, found: len(names) == 0}, nil
		}
		if !os.IsNotExist(err) {
			return spelling{}, err
		}
		spellingHook("failed", p)
		var parent, name string
		switch i := strings.LastIndex(p, sep); {
		case i < 0:
			parent, name = ".", p
		case i == 0:
			parent, name = sep, p[1:]
		default:
			parent, name = p[:i], p[i+1:]
		}
		if parent == p {
			return spelling{}, err
		}
		if name != "" && name != "." {
			names = append([]string{name}, names...)
		}
		p = parent
	}
}

// ambiguity is the reason a path that names more than one folder is refused, what being the
// path's description, or nil when err is another failure or none.
func ambiguity(what string, err error) error {
	if err == errAmbiguous {
		return stderr.New(what + " " + err.Error())
	}
	return nil
}

// parentAsGiven is the folder part of a file path, not cleaned: "a/link/../config.json" gives
// "a/link/..", the folder the kernel reaches, where filepath.Dir would give "a".
func parentAsGiven(p string) string {
	switch i := strings.LastIndex(p, string(os.PathSeparator)); {
	case i < 0:
		return "."
	case i == 0:
		return string(os.PathSeparator)
	default:
		return p[:i]
	}
}

// lockConfigFolder locks the folder that holds config.json, before config.json is read or
// seeded (W-0033 criterion 1): --config's folder, else the folder the canonical resolver gives.
// The daemon creates the default folder on a first run, as it always has, and then locks it;
// a missing --config folder fails as a missing config.json, and a --config folder whose path
// names more than one folder is refused, both before any lock file is made. The words of a
// refusal are exitFor's.
func lockConfigFolder(command, flagPath string, daemon bool) (*stationlock.Set, error) {
	op := errors.Op(command + ".lock")
	var dir string
	cfgFile := flagPath
	switch {
	case flagPath != "":
		dir = parentAsGiven(flagPath)
	case daemon:
		d, err := utils.WorkingDir()
		if err != nil {
			return nil, errors.New(op).WithErr(err).WithMsg("resolving working directory for default config path")
		}
		dir = d
	default:
		d, err := utils.ResolveWorkingDir()
		if err != nil {
			return nil, errors.New(op).WithErr(err).WithMsg("resolving working directory for default config path")
		}
		dir = d // it must exist: oneFolder, below
	}
	if cfgFile == "" {
		cfgFile = filepath.Join(dir, "config.json")
	}
	// The folder must be one folder however its path is read, and exist, before its lock file is
	// made: an ambiguous or missing one gets nothing (W-0033 criterion 1, amended 2026-12-20).
	exists, err := oneFolder(dir)
	if a := ambiguity("the folder of "+cfgFile, err); a != nil {
		return nil, errors.New(op).WithMsgf("%v. Nothing was changed", a)
	}
	if err == nil && !exists {
		err = &os.PathError{Op: "stat", Path: dir, Err: syscall.ENOENT}
	}
	if err != nil {
		return nil, errors.New(op).WithErr(err).WithMsgf("reading config file %s", cfgFile)
	}
	held := &stationlock.Set{}
	if err := lockFolder(held, dir); err != nil {
		held.Release()
		return nil, err
	}
	// Under that lock, a symbolic link at config.json is followed, and the folder of each name
	// along it is locked, before config.json is read or seeded (codex-380, P2; codex-381, P1;
	// codex-382, P2).
	if err := lockLinkChain(op, held, cfgFile); err != nil {
		held.Release()
		return nil, err
	}
	return held, nil
}

// lockLinkChain follows a symbolic link at cfgFile to its end, locking the folder of each name in
// the chain before that name is read: a link lives in its folder, and only a process that holds
// the folder rewrites it (the daemon seeds config.json in place of a dangling link), so no link
// along the chain changes unseen, and the folder of the file at its end, present or yet to be
// seeded, is held. A relative target is resolved from the link's own folder, as the kernel does,
// without cleaning; filepath.EvalSymlinks applies ".." after the links before it.
//
// The walk ends where a name does not exist, its folder already held: no config.json at all, or
// a link into an existing folder without its file. Anything else it cannot follow is refused, the
// links left as they are and nothing read or seeded (W-0033 criterion 1, amended 2026-12-21):
// a link into a folder that does not exist (another process could make and hold it before
// config.json is read; codex-388), a link that cannot be read, a target whose folder cannot be
// locked, and any other failed lookup, such as a target too long to look up once joined to its
// folder, though the kernel follows it name by name. A link reached through a folder that is
// itself a symbolic link, changed by a process that takes no lock, is beyond what any lock can
// see (a stated limit).
//
// After the walk, config.json is looked up through the whole chain, as its reader will, in
// folders now held. It may succeed, or find that the last name does not exist: a first run's to
// seed, or an offline command's to refuse. Anything else is refused there, before config.json
// is read. That covers a chain the kernel cannot follow either, a loop or more than 40 links in
// one lookup, which the walk can end within its own 40 steps, by following a link round folders
// it holds, or because the folder links on the way count to the kernel and not to the walk
// (codex-390); and a last name the walk never looked up, its 40 steps spent on the links before
// it (codex-391).
func lockLinkChain(op errors.Op, held *stationlock.Set, cfgFile string) error {
	last, err := lockEachLink(op, held, cfgFile)
	if err != nil {
		return err
	}
	_, err = os.Stat(cfgFile)
	switch {
	case err == nil, os.IsNotExist(err):
		return nil
	case stderr.Is(err, syscall.ELOOP):
		return errors.New(op).WithMsgf("reading config file %s: its links go round in a loop, or pass through more than 40 links in one lookup (%v). The link was left as it is", cfgFile, err)
	case last == cfgFile:
		return errors.New(op).WithErr(err).WithMsgf("reading config file %s", cfgFile)
	default:
		return errors.New(op).WithMsgf("reading config file %s: following its link to %s (%v). The link was left as it is", cfgFile, last, err)
	}
}

// lockEachLink is lockLinkChain's walk: it follows the links from cfgFile, locking the folder
// of each target before reading its name, and returns the last name it reached.
func lockEachLink(op errors.Op, held *stationlock.Set, cfgFile string) (string, error) {
	p := cfgFile
	// Linux follows at most 40 symbolic links in one pathname resolution (path_resolution(7));
	// a chain longer than that is ELOOP to its reader, and lockLinkChain's to refuse.
	for step := range 40 {
		fi, err := os.Lstat(p)
		switch {
		case os.IsNotExist(err):
			return p, nil
		case err != nil && step == 0:
			return "", errors.New(op).WithErr(err).WithMsgf("reading config file %s", cfgFile)
		case err != nil:
			return "", errors.New(op).WithMsgf("reading config file %s: following its link to %s (%v). The link was left as it is", cfgFile, p, err)
		case fi.Mode()&os.ModeSymlink == 0:
			return p, nil
		}
		t, err := os.Readlink(p)
		if err != nil {
			return "", errors.New(op).WithMsgf("reading config file %s: the link %s could not be read (%v). The link was left as it is", cfgFile, p, err)
		}
		if !filepath.IsAbs(t) {
			t = parentAsGiven(p) + string(os.PathSeparator) + t
		}
		dir, err := filepath.EvalSymlinks(parentAsGiven(t))
		if err != nil {
			return "", errors.New(op).WithMsgf("reading config file %s: it is a link to %s, in a folder that does not exist or cannot be reached (%v). The link was left as it is", cfgFile, t, err)
		}
		// The lock's own refusals, in use and an unsafe lock file, keep their codes and words
		// (exitFor finds them through the wrapping); any other failure names the link.
		if err := lockFolder(held, dir); err != nil {
			return "", errors.New(op).WithErr(err).WithMsgf("reading config file %s: it is a link to %s, whose folder could not be locked; the link was left as it is", cfgFile, t)
		}
		p = t
	}
	return p, nil
}

// lockDataFolder locks the data folder config.json names, when it is another folder, after
// config.json is read and before anything writes (criterion 1). Its path must name one folder
// however it is read (oneFolder). An absent data folder is created and locked by the daemon; an
// offline command refuses and leaves it absent (question 11).
func lockDataFolder(command string, held *stationlock.Set, dataDir string, daemon bool) error {
	op := errors.Op(command + ".lock")
	exists, err := oneFolder(dataDir)
	if err != nil {
		return dataFolderError(op, dataDir, err)
	}
	if !exists {
		if !daemon {
			return errors.New(op).WithMsgf("the data folder %s (data_dir in config.json) does not exist; only the daemon creates it. Nothing was changed", dataDir)
		}
		if err := os.MkdirAll(dataDir, 0o755); err != nil { // the mode utils.WorkingDir gives
			return errors.New(op).WithErr(err).WithMsgf("creating the data folder %s", dataDir)
		}
	}
	return lockFolder(held, dataDir)
}

// dataFolderError words a data folder that cannot be used.
func dataFolderError(op errors.Op, dataDir string, err error) error {
	what := "the data folder " + dataDir + " (data_dir in config.json)"
	if a := ambiguity(what, err); a != nil {
		return errors.New(op).WithMsgf("%v. Nothing was changed", a)
	}
	if err == syscall.ENOTDIR {
		return errors.New(op).WithMsgf("%s is not a folder. Nothing was changed", what)
	}
	return errors.New(op).WithErr(err).WithMsgf("reading the data folder %s", dataDir)
}

// holdStation is the daemon's first step: it locks the folder that holds config.json, loads
// config.json (seeding it on a first run with the default path), then locks the data folder
// when config.json puts it elsewhere, all before anything writes to station data. A refusal
// writes nothing and goes to stderr alone: the holder may be a restore that is moving the log
// folder. A config.json that cannot be loaded is also mirrored into smd.log, in a folder the
// daemon holds (logStartupFailure). On failure nothing stays held.
func holdStation(configPath string) (config.Config, string, *stationlock.Set, error) {
	held, err := lockConfigFolder("smd", configPath, true)
	if err != nil {
		return config.Config{}, "", nil, err
	}
	stationHeld = held
	// defaultConfigPath calls utils.WorkingDir as part of its resolution, which
	// MkdirAll-creates the directory before any write (the folder exists already: it was
	// created, on a first run, before it was locked).
	beforeConfigRead()
	cfg, firstRunPath, err := loadConfig(configPath)
	if err != nil {
		// Pre-logger failure: mirror into smd.log so a bad config.json isn't a
		// silent exit (stderr alone only reaches the journal). See logStartupFailure.
		logStartupFailure(err)
		held.Release()
		return config.Config{}, "", nil, err
	}
	if err := lockDataFolder("smd", held, cfg.DataDir, true); err != nil {
		held.Release()
		return config.Config{}, "", nil, err
	}
	afterStationLocked()
	return cfg, firstRunPath, held, nil
}

// holdOffline is the first step of an offline command that writes station data: a real import,
// both restore modes and a real provision (W-0033 criteria 1 and 3). It locks the folder that
// holds config.json, reads config.json without ever seeding it, then locks the data folder when
// config.json puts it elsewhere, all before the command opens its input, a database or the log,
// or contacts SM Cloud. A missing config folder is created by no one and gets no lock file; an
// existing one without config.json is refused, naming the file, with only its lock file left;
// an absent data folder is refused and left absent (questions 9 and 11). name is the
// subcommand ("import"); its refusal words, "smd import: …", are exitFor's. It returns the
// path config.json was read from. On failure nothing stays held.
func holdOffline(name, configPath string) (config.Config, string, *stationlock.Set, error) {
	op := errors.Op("smd." + name)
	held, err := lockConfigFolder(string(op), configPath, false)
	if err != nil {
		return config.Config{}, "", nil, err
	}
	beforeConfigRead()
	cfg, path, err := loadHeldConfig(op, held, configPath)
	if err != nil {
		held.Release()
		return config.Config{}, "", nil, err
	}
	afterStationLocked()
	return cfg, path, held, nil
}

// loadHeldConfig reads config.json from the folder held already holds, never seeding it, and
// adds the data folder's lock.
func loadHeldConfig(op errors.Op, held *stationlock.Set, configPath string) (config.Config, string, error) {
	path, err := provisionConfigPath(configPath)
	if err != nil {
		return config.Config{}, "", errors.New(op).WithErr(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		return config.Config{}, "", errors.New(op).WithErr(err).WithMsgf("load %s", path)
	}
	if err := lockDataFolder(string(op), held, cfg.DataDir, false); err != nil {
		return config.Config{}, "", err
	}
	return cfg, path, nil
}

// exitFor is a failed command's exit code and stderr line. A lock refusal gets its own code
// and the ruled words (question 5, Codex's wording), with command as their prefix; anything
// else, a lock call that failed without contention included, exits ExitError.
func exitFor(command string, err error) (int, string) {
	var inUse *stationlock.InUseError
	var unsafe *stationlock.UnsafeError
	switch {
	case stderr.As(err, &inUse):
		return ExitInUse, command + ": " + inUse.Error() +
			". Wait for the other command to finish, or stop the daemon (smctl stop for the service), then retry. No station data changed."
	case stderr.As(err, &unsafe):
		return ExitUnsafeLock, command + ": " + unsafe.Error() + ". It was left unchanged; no station data changed."
	}
	return ExitError, command + ": " + err.Error()
}
