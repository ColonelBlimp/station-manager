package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/ColonelBlimp/station-manager/internal/livestate"
)

// writeProgress is how far a durable write got.
type writeProgress struct {
	tmp      string // the write's unique temp file, once the rename is called
	renaming bool   // the rename was called and has not returned
	replaced bool   // the rename returned successfully: the new file is live
	onLive   func() // called once, as soon as the rename returns successfully
}

// writeOutcome is what a write left on disk.
type writeOutcome int

const (
	notReplaced writeOutcome = iota
	replaced
	outcomeUnknown
)

// outcome reads a write's outcome from its progress. Only a panic inside the rename leaves it to
// inference, and the unique temp file decides: still there, the rename did not consume it; gone,
// the file was replaced; unchecked, the outcome is unknown (codex-419, codex-420).
func (p *writeProgress) outcome(fs fsOps) writeOutcome {
	switch {
	case p.replaced:
		return replaced
	case !p.renaming:
		return notReplaced
	}
	_, err := fs.Stat(p.tmp)
	switch {
	case err == nil:
		return notReplaced
	case errors.Is(err, os.ErrNotExist):
		return replaced
	default:
		return outcomeUnknown
	}
}

// liveSave is one save's report to the live-state tracker: a reservation, resolved once.
type liveSave struct {
	change   *livestate.Change
	resolved bool
}

func (l *liveSave) commit() {
	if l.change != nil && !l.resolved {
		l.resolved = true
		l.change.Commit(nil)
	}
}

func (l *liveSave) abandon() {
	if l.change != nil && !l.resolved {
		l.resolved = true
		l.change.Abandon()
	}
}

// persistLocked writes next to s.Path for the three persist methods, under s.mu, and reports a
// save that changes config.json to the live-state tracker (W-0033 slice 2, step 3, group 2). A
// save whose bytes differ from the file on disk reserves before the write; a file that cannot be
// read counts as changed, since a refused backup is the safe outcome. The move is committed as
// soon as the rename returns successfully, before the folder sync, so a failed sync
// (DurabilityUncertain) still counts once. A failure before the rename, or the rename's own
// error, abandons it. Identical bytes reserve nothing, and with no tracker set nothing is read.
//
// A panic is decided by how far the write got, never by reading the destination, which may have
// been unreadable from the start (writeProgress.outcome). An unknown outcome counts as a move
// (the Operator's ruling of 2026-12-29), but does not make the replacement known. A known
// replacement is published to memory before the panic continues, as an ordinary return does,
// so a save after a recovered panic builds on the file on disk, not on stale memory. A tombstone
// is confirmed only by the callers' durable return, never here.
func (s *Service) persistLocked(next Config) (Durability, error) {
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return Durable, fmt.Errorf("marshalling config: %w", err)
	}
	fs := s.fsOrDefault()
	var save liveSave
	if s.live != nil && !fileHolds(fs, s.Path, data) {
		save.change = s.live.Reserve()
	}
	progress := writeProgress{onLive: save.commit}
	returned := false
	defer func() {
		switch progress.outcome(fs) {
		case replaced:
			save.commit()
			if !returned {
				s.Cfg = next
			}
		case outcomeUnknown:
			save.commit()
		default:
			save.abandon()
		}
	}()
	dur, err := writeBytesDurable(s.Path, data, fs, &progress)
	returned = true
	return dur, err
}

// fileHolds reports whether the file at path holds exactly data. A file that cannot be read does
// not.
func fileHolds(fs fsOps, path string, data []byte) bool {
	f, err := fs.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }() // read-only: a close error loses nothing
	// One byte past the save's own tells a longer file from an equal one; nothing more is read,
	// whatever the file's size (the clean-room review of 06f166a8).
	old, err := io.ReadAll(io.LimitReader(f, int64(len(data))+1))
	return err == nil && bytes.Equal(old, data)
}
