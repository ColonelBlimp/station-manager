package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ColonelBlimp/station-manager/internal/livestate"
	"github.com/stretchr/testify/require"
)

/*
   W-0033 slice 2, step 3, group 2: a save that changes config.json moves the
   live-state generation once, and a save that changes nothing moves nothing
   (criteria 3 and 4; the plan and its rulings are in the W-0033 dossier).

     LS1  a changing save moves once, by each persist method, with an app held too
     LS2  identical bytes, a no-op UpdateIfChanged and a rejected save move nothing
     LS3  a failure before or at the rename moves nothing; a failed folder sync moves once
     LS4  the order: resolved before, unresolved around the rename, the move visible
          inside the folder sync; an identical rewrite stays resolved throughout
     LS5  panics, decided by how far the write got, and memory after a known replacement
     LS6  the file apart from memory: a failed memory-first save, a forced rewrite of
          raw bytes alone, and the write after a confirmed tombstone
     LS7  an unreadable file counts as changed; with no tracker nothing is read
*/

var errLiveInjected = errors.New("injected failure")

// liveFS is the real file system with a hook at every step of a durable write, which a test uses
// to pause or panic there, and one step that fails instead. Steps: read, create, write, sync,
// rename (before the real rename), renamed (after it, before Rename returns), syncdir, and
// removed (after a cleanup's real remove).
type liveFS struct {
	real        fsOps
	hook        func(step string)
	failAt      string
	readErr     error // ReadPrefix's answer, for a file that cannot be read
	tempStatErr error // Stat's answer for a temp file, for a rename whose outcome is unknown
	mu          sync.Mutex
	reads       int
	largestRead int // the most bytes one ReadPrefix returned
}

func (f *liveFS) at(step string) {
	if f.hook != nil {
		f.hook(step)
	}
}

func (f *liveFS) fails(step string) error {
	if step == f.failAt {
		return errLiveInjected
	}
	return nil
}

func (f *liveFS) Stat(name string) (os.FileInfo, error) {
	if f.tempStatErr != nil && strings.HasSuffix(name, ".tmp") {
		return nil, f.tempStatErr
	}
	return f.real.Stat(name)
}

func (f *liveFS) ReadPrefix(name string, n int64) ([]byte, error) {
	f.mu.Lock()
	f.reads++
	f.mu.Unlock()
	f.at("read")
	if f.readErr != nil {
		return nil, f.readErr
	}
	b, err := f.real.ReadPrefix(name, n)
	f.mu.Lock()
	f.largestRead = max(f.largestRead, len(b))
	f.mu.Unlock()
	return b, err
}

func (f *liveFS) readCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

func (f *liveFS) CreateTemp(dir, pattern string) (fsFile, error) {
	f.at("create")
	if err := f.fails("create"); err != nil {
		return nil, err
	}
	file, err := f.real.CreateTemp(dir, pattern)
	if err != nil {
		return nil, err
	}
	return &liveFile{fsFile: file, fs: f}, nil
}

func (f *liveFS) Rename(oldpath, newpath string) error {
	f.at("rename")
	if err := f.fails("rename"); err != nil {
		return err
	}
	if err := f.real.Rename(oldpath, newpath); err != nil {
		return err
	}
	f.at("renamed")
	return nil
}

func (f *liveFS) SyncDir(dir string) error {
	f.at("syncdir")
	if err := f.fails("syncdir"); err != nil {
		return err
	}
	return f.real.SyncDir(dir)
}

func (f *liveFS) Remove(name string) error {
	err := f.real.Remove(name)
	f.at("removed")
	return err
}

type liveFile struct {
	fsFile
	fs *liveFS
}

func (l *liveFile) Write(p []byte) (int, error) {
	l.fs.at("write")
	if err := l.fs.fails("write"); err != nil {
		return 0, err
	}
	return l.fsFile.Write(p)
}

func (l *liveFile) Sync() error {
	l.fs.at("sync")
	if err := l.fs.fails("sync"); err != nil {
		return err
	}
	return l.fsFile.Sync()
}

func liveNoop(*Config) error { return nil }

// liveService is a config on disk whose file already holds exactly what a save of the unchanged
// memory writes (one save made it so), writing through fs and reporting to a fresh tracker.
func liveService(t *testing.T, fs *liveFS) (*Service, *livestate.Tracker) {
	t.Helper()
	svc := loadedService(t, nil)
	_, err := svc.Update(liveNoop)
	require.NoError(t, err)
	svc.fs = fs
	tr := livestate.New()
	svc.SetLiveState(tr)
	return svc, tr
}

// loadedService is a default config, changed by mut, written and loaded as a start loads it.
func loadedService(t *testing.T, mut func(*Config)) *Service {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	cfg := DefaultConfig(dir)
	if mut != nil {
		mut(&cfg)
	}
	_, err := WriteJSON(path, cfg)
	require.NoError(t, err)
	loaded, err := Load(path)
	require.NoError(t, err)
	svc := New(loaded)
	svc.SetPath(path)
	return svc
}

// liveGen is a resolved reading's generation; an unresolved reading fails the test.
func liveGen(t *testing.T, tr *livestate.Tracker) uint64 {
	t.Helper()
	g, ok := tr.Read().Generation()
	require.True(t, ok, "the live-state reading is unresolved; want it resolved")
	return g
}

// diskAgent is the user agent config.json holds now, read past the service.
func diskAgent(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var c Config
	require.NoError(t, json.Unmarshal(data, &c))
	return c.UserAgent
}

// gate pauses a save at one step until released.
type gate struct {
	step             string
	reached, release chan struct{}
}

func newGate(step string) *gate {
	return &gate{step: step, reached: make(chan struct{}), release: make(chan struct{})}
}

func (g *gate) at(step string) {
	if step == g.step {
		close(g.reached)
		<-g.release
	}
}

func waitLive(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func panicAt(step string) func(string) {
	return func(s string) {
		if s == step {
			panic(fmt.Sprintf("injected panic at %s", step))
		}
	}
}

func TestLiveState_LS1_AChangingSaveMovesOnce(t *testing.T) {
	saves := map[string]func(*Service) error{
		"Update": func(s *Service) error { _, err := s.Update(touch); return err },
		"UpdateIfChanged": func(s *Service) error {
			_, _, err := s.UpdateIfChanged(false, touch)
			return err
		},
		"UpdateInMemoryThenPersist": func(s *Service) error { _, err := s.UpdateInMemoryThenPersist(touch); return err },
	}
	for name, save := range saves {
		t.Run(name, func(t *testing.T) {
			svc, tr := liveService(t, &liveFS{real: osFS{}})
			g := liveGen(t, tr)
			require.NoError(t, save(svc))
			require.Equal(t, g+1, liveGen(t, tr), "a save that changes config.json moves the generation once")

			// With an app held the save still moves (the Operator's ruling of 2026-12-29).
			tr.Move(func(s *livestate.State) { s.AppHeld = true })
			g = liveGen(t, tr)
			require.NoError(t, save(svc))
			require.Equal(t, g+1, liveGen(t, tr), "a changing save moves with an app held too")
		})
	}
}

func TestLiveState_LS2_ASaveThatChangesNothingMovesNothing(t *testing.T) {
	t.Run("an Update that writes identical bytes", func(t *testing.T) {
		fs := &liveFS{real: osFS{}}
		svc, tr := liveService(t, fs)
		g := liveGen(t, tr)
		_, err := svc.Update(liveNoop)
		require.NoError(t, err)
		require.Equal(t, g, liveGen(t, tr), "identical bytes move nothing")
		require.Equal(t, 1, fs.readCount(), "the save compares with the file on disk")
	})
	t.Run("a no-op UpdateIfChanged and a forced identical rewrite", func(t *testing.T) {
		svc, tr := liveService(t, &liveFS{real: osFS{}})
		g := liveGen(t, tr)
		_, _, err := svc.UpdateIfChanged(false, liveNoop)
		require.NoError(t, err)
		_, _, err = svc.UpdateIfChanged(true, liveNoop)
		require.NoError(t, err)
		require.Equal(t, g, liveGen(t, tr))
	})
	t.Run("an identical memory-first save", func(t *testing.T) {
		svc, tr := liveService(t, &liveFS{real: osFS{}})
		g := liveGen(t, tr)
		_, err := svc.UpdateInMemoryThenPersist(liveNoop)
		require.NoError(t, err)
		require.Equal(t, g, liveGen(t, tr))
	})
	t.Run("a rejected save reserves nothing", func(t *testing.T) {
		fs := &liveFS{real: osFS{}}
		svc, tr := liveService(t, fs)
		g := liveGen(t, tr)
		refuse := func(*Config) error { return errLiveInjected }
		_, err := svc.Update(refuse)
		require.ErrorIs(t, err, errLiveInjected)
		_, _, err = svc.UpdateIfChanged(true, refuse)
		require.ErrorIs(t, err, errLiveInjected)
		require.Equal(t, g, liveGen(t, tr))
		require.Zero(t, fs.readCount(), "a rejected save never reaches the comparison")
	})
}

func TestLiveState_LS3_FailedAndUncertainWrites(t *testing.T) {
	for _, step := range []string{"create", "write", "sync", "rename"} {
		t.Run("a failure at "+step+" moves nothing", func(t *testing.T) {
			svc, tr := liveService(t, &liveFS{real: osFS{}, failAt: step})
			before := diskAgent(t, svc.Path)
			g := liveGen(t, tr)
			_, err := svc.Update(touch)
			require.ErrorIs(t, err, errLiveInjected)
			require.Equal(t, g, liveGen(t, tr), "the new file never went live")
			require.Equal(t, before, diskAgent(t, svc.Path))
		})
	}
	t.Run("a failed folder sync moves once", func(t *testing.T) {
		svc, tr := liveService(t, &liveFS{real: osFS{}, failAt: "syncdir"})
		g := liveGen(t, tr)
		dur, err := svc.Update(touch)
		require.NoError(t, err)
		require.Equal(t, DurabilityUncertain, dur)
		require.Equal(t, g+1, liveGen(t, tr), "the file is live: the move counts once")
	})
}

func TestLiveState_LS4_TheOrderOfASave(t *testing.T) {
	t.Run("a changing save", func(t *testing.T) {
		comparing, beforeRename, afterRename, inSync := newGate("read"), newGate("rename"), newGate("renamed"), newGate("syncdir")
		fs := &liveFS{real: osFS{}}
		svc, tr := liveService(t, fs)
		fs.hook = func(s string) { comparing.at(s); beforeRename.at(s); afterRename.at(s); inSync.at(s) }
		old := diskAgent(t, svc.Path)
		g := liveGen(t, tr)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = svc.Update(touch)
		}()

		waitLive(t, comparing.reached, "the save to compare with the file on disk")
		require.True(t, tr.Read().Resolved(), "while the save compares, nothing is reserved yet (codex-421)")
		require.Equal(t, g, liveGen(t, tr))
		close(comparing.release)

		waitLive(t, beforeRename.reached, "the save to reach its rename")
		require.Equal(t, old, diskAgent(t, svc.Path), "before the rename the file holds the old bytes")
		require.False(t, tr.Read().Resolved(), "before the rename the reading is unresolved")
		close(beforeRename.release)

		waitLive(t, afterRename.reached, "the rename to replace the file")
		require.Equal(t, old+"x", diskAgent(t, svc.Path), "after the rename the file holds the new bytes")
		require.False(t, tr.Read().Resolved(), "after the rename and before the commit the reading is unresolved")
		close(afterRename.release)

		waitLive(t, inSync.reached, "the folder sync")
		require.True(t, tr.Read().Resolved(), "inside the folder sync the move is already visible: the reading is resolved")
		require.Equal(t, g+1, liveGen(t, tr), "inside the folder sync the move is already visible")
		close(inSync.release)
		waitLive(t, done, "the save to return")
		require.Equal(t, g+1, liveGen(t, tr))
	})
	t.Run("an identical rewrite stays resolved", func(t *testing.T) {
		comparing, paused := newGate("read"), newGate("renamed")
		fs := &liveFS{real: osFS{}}
		svc, tr := liveService(t, fs)
		fs.hook = func(s string) { comparing.at(s); paused.at(s) }
		g := liveGen(t, tr)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = svc.Update(liveNoop)
		}()
		waitLive(t, comparing.reached, "the identical rewrite to compare with the file on disk")
		require.True(t, tr.Read().Resolved(), "an identical rewrite never reserves, even while it compares (codex-421)")
		require.Equal(t, g, liveGen(t, tr))
		close(comparing.release)
		waitLive(t, paused.reached, "the identical rewrite's rename")
		require.Equal(t, g, liveGen(t, tr), "an identical rewrite leaves the reading resolved and unchanged")
		close(paused.release)
		waitLive(t, done, "the save to return")
		require.Equal(t, g, liveGen(t, tr))
	})
}

func TestLiveState_LS5_Panics(t *testing.T) {
	for _, tc := range []struct {
		name        string
		fs          *liveFS
		panicked    string
		moves       uint64
		replaced    bool // the file and memory hold the new configuration
		description string
	}{
		{name: "a temp sync panic over an unreadable file",
			fs:       &liveFS{readErr: os.ErrPermission, hook: panicAt("sync")},
			panicked: "injected panic at sync", moves: 0,
			description: "an unreadable file is a reason to reserve, not evidence of a replacement"},
		{name: "a panic inside the rename after it replaced the file",
			fs:       &liveFS{hook: panicAt("renamed")},
			panicked: "injected panic at renamed", moves: 1, replaced: true,
			description: "the temp file was consumed: a known replacement"},
		{name: "a panic inside the rename before it renamed",
			fs:       &liveFS{hook: panicAt("rename")},
			panicked: "injected panic at rename", moves: 0,
			description: "the temp file is still there: nothing was replaced"},
		{name: "a panic inside the rename whose outcome cannot be checked",
			fs:       &liveFS{tempStatErr: os.ErrPermission, hook: panicAt("rename")},
			panicked: "injected panic at rename", moves: 1,
			description: "the unknown outcome counts as a move (the Operator's ruling of 2026-12-29), and memory is left as it was"},
		{name: "a rename error whose cleanup panics",
			fs:       &liveFS{failAt: "rename", hook: panicAt("removed")},
			panicked: "injected panic at removed", moves: 0,
			description: "the rename's failure is recorded before the cleanup"},
		{name: "a panic in the folder sync",
			fs:       &liveFS{hook: panicAt("syncdir")},
			panicked: "injected panic at syncdir", moves: 1, replaced: true,
			description: "the move was committed when the rename returned; it is not counted again"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.fs.real = osFS{}
			hook, readErr := tc.fs.hook, tc.fs.readErr
			tc.fs.hook, tc.fs.readErr = nil, nil // set up through the real steps
			svc, tr := liveService(t, tc.fs)
			tc.fs.hook, tc.fs.readErr = hook, readErr
			old := diskAgent(t, svc.Path)
			g := liveGen(t, tr)

			require.PanicsWithValue(t, tc.panicked, func() { _, _ = svc.Update(touch) }, "the original panic continues")

			require.Equal(t, g+tc.moves, liveGen(t, tr), tc.description)
			want := old
			if tc.replaced {
				want = old + "x"
			}
			require.Equal(t, want, diskAgent(t, svc.Path), "config.json")
			require.Equal(t, want, svc.Snapshot().UserAgent, "memory follows a known replacement only")
		})
	}
	t.Run("a panic in the folder sync confirms no tombstone", func(t *testing.T) {
		svc := loadedService(t, func(c *Config) { c.DefaultLogbookChange = tombstone(RemovedWithdrawn) })
		svc.fs = &liveFS{real: osFS{}, hook: panicAt("syncdir")}
		tr := livestate.New()
		svc.SetLiveState(tr)
		g := liveGen(t, tr)
		require.Panics(t, func() { _, _ = svc.Update(touch) })
		require.Equal(t, g+1, liveGen(t, tr))
		got := svc.Snapshot()
		require.NotNil(t, got.DefaultLogbookChange, "durability was never proven, so the tombstone stays in memory")
		require.True(t, strings.HasSuffix(got.UserAgent, "x"), "memory holds the replacement")
	})
}

func TestLiveState_LS6_TheFileApartFromMemory(t *testing.T) {
	t.Run("a failed memory-first save, then the save that writes it", func(t *testing.T) {
		fs := &liveFS{real: osFS{}}
		svc, tr := liveService(t, fs)
		old := diskAgent(t, svc.Path)
		g := liveGen(t, tr)
		fs.failAt = "write"
		_, err := svc.UpdateInMemoryThenPersist(touch)
		require.ErrorIs(t, err, errLiveInjected)
		require.Equal(t, old+"x", svc.Snapshot().UserAgent, "memory wins regardless of the disk outcome")
		require.Equal(t, old, diskAgent(t, svc.Path))
		require.Equal(t, g, liveGen(t, tr), "nothing reached the file")

		fs.failAt = ""
		_, err = svc.Update(liveNoop)
		require.NoError(t, err)
		require.Equal(t, old+"x", diskAgent(t, svc.Path))
		require.Equal(t, g+1, liveGen(t, tr), "the file changes, though memory did not")
	})
	t.Run("a forced rewrite of the raw bytes alone", func(t *testing.T) {
		svc, tr := liveService(t, &liveFS{real: osFS{}})
		data, err := os.ReadFile(svc.Path)
		require.NoError(t, err)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(data, &raw))
		compact, err := json.Marshal(raw)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(svc.Path, compact, 0o600))
		g := liveGen(t, tr)

		changes, _, err := svc.UpdateIfChanged(true, liveNoop)
		require.NoError(t, err)
		require.Empty(t, changes, "no typed field changes")
		require.Equal(t, g+1, liveGen(t, tr), "the bytes on disk change")
		_, _, err = svc.UpdateIfChanged(true, liveNoop)
		require.NoError(t, err)
		require.Equal(t, g+1, liveGen(t, tr), "the identical forced rewrite after it moves nothing")
	})
	t.Run("the write after a confirmed tombstone", func(t *testing.T) {
		svc := loadedService(t, func(c *Config) { c.DefaultLogbookChange = tombstone(RemovedWithdrawn) })
		svc.fs = &liveFS{real: osFS{}}
		tr := livestate.New()
		svc.SetLiveState(tr)
		g := liveGen(t, tr)
		_, err := svc.Update(touch)
		require.NoError(t, err)
		require.Nil(t, svc.Snapshot().DefaultLogbookChange, "a durable write confirmed the tombstone, from memory only")
		require.Equal(t, g+1, liveGen(t, tr))

		_, err = svc.Update(liveNoop)
		require.NoError(t, err)
		require.Equal(t, g+2, liveGen(t, tr), "removing the tombstone from disk changes the file")
		_, err = svc.Update(liveNoop)
		require.NoError(t, err)
		require.Equal(t, g+2, liveGen(t, tr), "and the save after it changes nothing")
	})
}

func TestLiveState_LS7_UnreadableFilesAndNoTracker(t *testing.T) {
	t.Run("an unreadable file counts as changed", func(t *testing.T) {
		fs := &liveFS{real: osFS{}}
		svc, tr := liveService(t, fs)
		g := liveGen(t, tr)
		fs.readErr = os.ErrPermission
		_, err := svc.Update(liveNoop)
		require.NoError(t, err)
		require.Equal(t, g+1, liveGen(t, tr), "a refused backup is the safe outcome; a passed one is not")
	})
	t.Run("with no tracker nothing is read, and memory still follows a replacement", func(t *testing.T) {
		fs := &liveFS{real: osFS{}}
		svc := loadedService(t, nil)
		svc.fs = fs
		_, err := svc.Update(touch)
		require.NoError(t, err)
		require.Zero(t, fs.readCount(), "with no tracker set, nothing is read or compared")

		old := svc.Snapshot().UserAgent
		fs.hook = panicAt("renamed")
		require.Panics(t, func() { _, _ = svc.Update(touch) })
		require.Equal(t, old+"x", svc.Snapshot().UserAgent, "a known replacement is published before the panic continues")
	})
}

// The comparison before a save reads at most one byte more than the save writes, so a config.json
// replaced by a file of any size cannot make a save read it into memory under the lock (the
// clean-room review of 06f166a8). The bytes the process read show what the read consumed, which
// the slice it returned cannot: a whole read cut down to a prefix returns the same slice
// (codex-423). A longer file still differs, so the save moves once.
func TestLiveState_LS8_TheComparisonReadsABoundedPrefix(t *testing.T) {
	fs := &liveFS{real: osFS{}}
	svc, tr := liveService(t, fs)
	g := liveGen(t, tr)
	data, err := os.ReadFile(svc.Path)
	require.NoError(t, err)
	// A sparse tail makes the file far larger than any save, without using the disk space.
	require.NoError(t, os.Truncate(svc.Path, 64<<20))

	before := processBytesRead(t)
	_, err = svc.Update(liveNoop)
	consumed := processBytesRead(t) - before
	require.NoError(t, err)
	require.Less(t, consumed, int64(1<<20), "the save read a short prefix of the 64 MiB file, not the file")
	fs.mu.Lock()
	largest := fs.largestRead
	fs.mu.Unlock()
	require.LessOrEqual(t, largest, len(data)+1, "the comparison reads at most one byte more than the save writes")
	require.Equal(t, g+1, liveGen(t, tr), "a longer file is a change: the save moves once")
	after, err := os.ReadFile(svc.Path)
	require.NoError(t, err)
	require.Equal(t, data, after, "the save replaced the long file")
}

// processBytesRead is how many bytes this process has read through read system calls: rchar in
// Linux's /proc/self/io, summed over all its threads. The hosted runner is Linux.
func processBytesRead(t *testing.T) int64 {
	t.Helper()
	b, err := os.ReadFile("/proc/self/io")
	require.NoError(t, err, "measuring what a read consumed needs Linux's /proc/self/io")
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "rchar: "); ok {
			n, err := strconv.ParseInt(v, 10, 64)
			require.NoError(t, err)
			return n
		}
	}
	t.Fatal("/proc/self/io has no rchar line")
	return 0
}
