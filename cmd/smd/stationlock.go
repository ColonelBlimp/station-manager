package main

import (
	stderr "errors"
	"os"
	"path/filepath"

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

// afterStationLocked runs once the daemon holds its folders, before it writes anything: a seam
// so a test stops the daemon there.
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

// lockConfigFolder locks the folder that holds config.json, before config.json is read or
// seeded (W-0033 criterion 1): --config's folder, else the folder the canonical resolver gives.
// The daemon creates the default folder on a first run, as it always has, and then locks it;
// a missing --config folder fails as a missing config.json, and nothing is created. The words
// of a refusal are exitFor's.
func lockConfigFolder(command, flagPath string, daemon bool) (*stationlock.Set, error) {
	op := errors.Op(command + ".lock")
	var dir string
	switch {
	case flagPath != "":
		dir = filepath.Dir(flagPath)
		if _, err := os.Stat(dir); err != nil {
			return nil, errors.New(op).WithErr(err).WithMsgf("reading config file %s", flagPath)
		}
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
		if _, err := os.Stat(d); err != nil {
			return nil, errors.New(op).WithErr(err).WithMsgf("reading config file %s", filepath.Join(d, "config.json"))
		}
		dir = d
	}
	held := &stationlock.Set{}
	if err := lockFolder(held, dir); err != nil {
		return nil, err
	}
	return held, nil
}

// lockDataFolder locks the data folder config.json names, when it is another folder, after
// config.json is read and before anything writes (criterion 1). An absent data folder is
// created and locked by the daemon; an offline command refuses and leaves it absent
// (question 11).
func lockDataFolder(command string, held *stationlock.Set, dataDir string, daemon bool) error {
	op := errors.Op(command + ".lock")
	if _, err := os.Stat(dataDir); err != nil {
		if !os.IsNotExist(err) {
			return errors.New(op).WithErr(err).WithMsgf("reading the data folder %s", dataDir)
		}
		if !daemon {
			return errors.New(op).WithMsgf("the data folder %s (data_dir in config.json) does not exist; only the daemon creates it. Nothing was changed", dataDir)
		}
		if err := os.MkdirAll(dataDir, 0o755); err != nil { // the mode utils.WorkingDir gives
			return errors.New(op).WithErr(err).WithMsgf("creating the data folder %s", dataDir)
		}
	}
	return lockFolder(held, dataDir)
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
