package main

import (
	"encoding/json"
	stderrors "errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ColonelBlimp/station-manager/internal/stationlock"
)

// holdForStartupLog makes dir a folder this process holds, as run does before anything can
// fail, for the length of the test.
func holdForStartupLog(t *testing.T, dir string) {
	t.Helper()
	l, err := stationlock.Acquire(dir)
	require.NoError(t, err)
	stationHeld = &stationlock.Set{}
	stationHeld.Add(l)
	t.Cleanup(func() {
		stationHeld.Release()
		stationHeld = nil
	})
}

// A startup failure writes only into a folder this process holds (W-0033 criterion 2): not
// into the default working folder when only another folder is held, not when nothing is held,
// and the folder is never created.
func TestLogStartupFailure_WritesOnlyIntoAHeldFolder(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("SM_WORKING_DIR", tmp)
	logStartupFailure(stderrors.New("nothing held"))
	holdForStartupLog(t, t.TempDir())
	logStartupFailure(stderrors.New("another folder held"))
	entries, err := os.ReadDir(tmp)
	require.NoError(t, err)
	require.Empty(t, entries, "an unheld working folder gains nothing")

	absent := filepath.Join(t.TempDir(), "absent")
	t.Setenv("SM_WORKING_DIR", absent)
	logStartupFailure(stderrors.New("an absent working folder"))
	_, err = os.Lstat(absent)
	require.True(t, os.IsNotExist(err), "the working folder is never created here")
}

// A pre-logger startup error must land in smd.log (not just stderr/journal), so a
// misconfigured config.json isn't a silent exit on a fresh deploy.
func TestLogStartupFailure_WritesToSmdLog(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("SM_WORKING_DIR", tmp) // utils.ResolveWorkingDir() resolves here
	holdForStartupLog(t, tmp)

	logStartupFailure(stderrors.New("invalid config (bad_field): boom"))

	data, err := os.ReadFile(filepath.Join(tmp, "log", "smd.log"))
	require.NoError(t, err, "smd.log should exist with the startup error")

	var rec map[string]string
	require.NoError(t, json.Unmarshal(data, &rec), "line is valid zerolog-shaped JSON")
	require.Equal(t, "error", rec["level"])
	require.Contains(t, rec["error"], "invalid config (bad_field): boom")
	require.Contains(t, rec["message"], "config.json")
}

func TestLogStartupFailure_NilIsNoOp(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("SM_WORKING_DIR", tmp)
	holdForStartupLog(t, tmp)
	logStartupFailure(nil)
	_, err := os.Stat(filepath.Join(tmp, "log", "smd.log"))
	require.True(t, os.IsNotExist(err), "a nil error writes nothing")
}

// Two failures append (don't truncate) — a restart loop leaves a trail.
func TestLogStartupFailure_Appends(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("SM_WORKING_DIR", tmp)
	holdForStartupLog(t, tmp)
	logStartupFailure(stderrors.New("first"))
	logStartupFailure(stderrors.New("second"))
	data, err := os.ReadFile(filepath.Join(tmp, "log", "smd.log"))
	require.NoError(t, err)
	require.Contains(t, string(data), "first")
	require.Contains(t, string(data), "second")
}
