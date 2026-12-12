package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	stderr "errors"
	"time"

	"github.com/aarondl/sqlboiler/v4/queries/qm"

	"github.com/ColonelBlimp/station-manager/internal/database/sqlite/adapters"
	"github.com/ColonelBlimp/station-manager/internal/database/sqlite/models"
	"github.com/ColonelBlimp/station-manager/internal/errors"
	"github.com/ColonelBlimp/station-manager/internal/types"
)

// What the Session panel reads (ADR 0100 §7, §8; W-0029 part 6): the open
// session's contacts and the closed sessions Continue offers. (A read of one
// contact was built with these and removed in the cutover: the page reads the
// whole ordered list for every change, and a route nothing calls is not kept.) Each answer is ONE snapshot of the file, and carries the session
// generation it was read at: a window draws an answer only for the session and
// generation it is showing, so the three must never be of different moments.
//
// The generation orders changes of the SESSION. It does not order changes to a
// session's contacts: a contact joining, edited or deleted moves no
// generation. What orders two answers about one contact is that contact's own
// edit counter (types.Qso.Revision, ADR 0050).
//
// These read and change nothing. They do not take the writer's position, and
// they know nothing of which app is running: what a session's state is CALLED
// for a caller is the API's to say (GET /v1/operating-session).

// SessionMembers is the open session's contacts.
type SessionMembers struct {
	Generation int64
	// SessionID is the open session, "" when none is open.
	SessionID string
	// Members are its contacts that are not deleted, the newest stored first.
	Members []types.Qso
}

// ClosedSession is one line of Continue's list.
type ClosedSession struct {
	ID          string
	LogbookUUID string
	// OpenedAt is the session's first start.
	OpenedAt time.Time
	// LatestSittingStartedAt is the start of its last sitting: what the list is
	// ordered by.
	LatestSittingStartedAt time.Time
	// LatestSittingEndedAt is that sitting's end, nil when the end was not
	// confirmed: no end time is made up for it (ADR 0100 §8).
	LatestSittingEndedAt *time.Time
	// AnEndUnconfirmed is whether the end of ANY of its sittings was not
	// confirmed, the last or an earlier one.
	AnEndUnconfirmed bool
	// ContactCount is how many of its members are contacts not deleted. It can
	// be 0: a session whose only contact was deleted is still a session.
	ContactCount int
}

// ClosedSessions is Continue's list.
type ClosedSessions struct {
	Generation int64
	// DefaultLogbookUUID is the logbook the list is of, "" when the file has no
	// default logbook; then the list is empty.
	DefaultLogbookUUID string
	Sessions           []ClosedSession
	// More is whether closed sessions beyond this page exist.
	More bool
	// Stale is set for a further page (ClosedSessionsAfter) of a list that is
	// no longer the one its first page was of. Then Sessions is empty and the
	// caller reads the list again from its start.
	Stale bool
}

// sessionReadGap is a test-only seam, nil in production: it runs inside each of
// these reads after its first read of the file and before its next, which is
// where a read made of two snapshots would see what was written in between.
var sessionReadGap func()

func betweenSessionReads() {
	if sessionReadGap != nil {
		sessionReadGap()
	}
}

// readSnapshot runs fn in one read transaction: one snapshot of the file.
func (s *Service) readSnapshot(ctx context.Context, op errors.Op, what string, fn func(ctx context.Context, tx *sql.Tx) error) error {
	if err := checkService(op, s); err != nil {
		return err
	}
	h, err := s.getOpenHandle(op)
	if err != nil {
		return err
	}
	ctx, cancel := s.ensureCtxTimeout(ctx)
	defer cancel()
	tx, err := h.BeginTx(ctx, nil)
	if err != nil {
		return errors.New(op).WithErr(err).WithMsg("begin")
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(ctx, tx); err != nil {
		return errors.New(op).WithErr(err).WithMsg(what)
	}
	return nil
}

// openSessionOf reads the generation and the open session's id ("" for none).
func openSessionOf(ctx context.Context, tx *sql.Tx) (generation int64, sessionID string, err error) {
	var id sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT m.session_generation, (SELECT s.id FROM operating_session s WHERE s.closed_at IS NULL)
		FROM archive_metadata m WHERE m.singleton = 1`).Scan(&generation, &id)
	if stderr.Is(err, sql.ErrNoRows) {
		return 0, "", errors.ErrNotFound
	}
	return generation, id.String, err
}

// memberOf limits a contact query to the members of a session. The models add
// "not deleted" themselves.
func memberOf(sessionID string) qm.QueryMod {
	return qm.Where(`qso.id IN (SELECT qso_id FROM operating_session_member WHERE session_id = ?)`, sessionID)
}

// OperatingSessionMembersWithContext reads the open session's contacts that
// are not deleted, the newest stored first, with the session's id and the
// generation, in one snapshot. With no session open it answers none. A file
// with no archive identity is errors.ErrNotFound.
func (s *Service) OperatingSessionMembersWithContext(ctx context.Context) (SessionMembers, error) {
	const op errors.Op = "sqlite.Service.OperatingSessionMembersWithContext"
	var out SessionMembers
	err := s.readSnapshot(ctx, op, "read the operating session's contacts", func(ctx context.Context, tx *sql.Tx) error {
		var err error
		if out.Generation, out.SessionID, err = openSessionOf(ctx, tx); err != nil || out.SessionID == "" {
			return err
		}
		betweenSessionReads()
		rows, err := models.Qsos(memberOf(out.SessionID), qm.OrderBy("qso.id DESC")).All(ctx, tx)
		if err != nil {
			return err
		}
		out.Members = make([]types.Qso, 0, len(rows))
		for _, row := range rows {
			// A contact that cannot be read fails the answer: a list with a row
			// left out would be drawn as the whole session.
			q, err := adapters.QsoModelToType(row)
			if err != nil {
				return err
			}
			out.Members = append(out.Members, q)
		}
		return nil
	})
	if err != nil {
		return SessionMembers{}, err
	}
	return out, nil
}

// SessionSelection is what an email or export of the open session is checked
// against (ADR 0100 §7; W-0029 part 8): the open session, with the lifetime
// that holds it, and how many of the contacts a request names are not its
// members, of one snapshot of the file.
type SessionSelection struct {
	// Open is the open session, nil when none is.
	Open *OperatingSession
	// NonMembers is how many of the UUIDs named are not stored as members of
	// the open session: no contact has the UUID, or its contact is in no
	// session or in another. A member deleted since is still a member: its
	// membership is kept (0020_operating_session). With no session open, every
	// UUID counts.
	NonMembers int
	// CloseOwed is whether the start's tests would close Open: an arrival is
	// owed, or it is of an earlier default. A start whose own test could not
	// write leaves it open until an admission closes it (codex-321).
	CloseOwed bool
}

// nonMembersSQL counts the UUIDs in ?1, a JSON array, that are not stored as
// members of session ?2, deleted contacts included. The array is one bound
// argument however many it holds (see stampInTx).
const nonMembersSQL = `SELECT COUNT(*) FROM json_each(?1) j
	WHERE NOT EXISTS (SELECT 1 FROM qso q JOIN operating_session_member m ON m.qso_id = q.id
		WHERE q.uuid = j.value AND m.session_id = ?2)`

// OperatingSessionSelectionWithContext reads the open session, whether a close
// is owed to it, and how many of uuids, which the caller has made distinct, are
// not its members, in one snapshot.
func (s *Service) OperatingSessionSelectionWithContext(ctx context.Context, uuids []string) (SessionSelection, error) {
	const op errors.Op = "sqlite.Service.OperatingSessionSelectionWithContext"
	named, err := json.Marshal(uuids)
	if err != nil {
		return SessionSelection{}, errors.New(op).WithErr(err).WithMsg("marshal the contacts named")
	}
	var out SessionSelection
	err = s.readSnapshot(ctx, op, "read the operating session's selection", func(ctx context.Context, tx *sql.Tx) error {
		c := &sessionTx{ctx: ctx, tx: tx, served: s.servedActivation.Load()}
		var err error
		if out.Open, err = c.open(); err != nil {
			return err
		}
		session := ""
		if out.Open != nil {
			h, err := c.head()
			if err != nil {
				return err
			}
			session, out.CloseOwed = out.Open.ID, c.closeOwed(h, out.Open)
		}
		betweenSessionReads()
		return tx.QueryRowContext(ctx, nonMembersSQL, string(named), session).Scan(&out.NonMembers)
	})
	if err != nil {
		return SessionSelection{}, err
	}
	return out, nil
}

// ClosedSessionsAfter names where a further page of Continue's list begins:
// after the last session of the page before it, in the list as it was at that
// page's generation.
type ClosedSessionsAfter struct {
	Generation int64
	SessionID  string
}

// Continue's list (ADR 0100 §8) is the closed sessions bound to a logbook, by
// the start of each one's latest sitting, the most recent first, the later id
// first among equal starts. closedSessionsOf is those sessions, each with its
// latest sitting; its one parameter is the logbook.
//
// The inner join leaves out a closed session with no sitting. The record never
// makes one, and the schema does not forbid it: closedSessionsUnreadableSQL
// looks for one first, and the read fails rather than list a history without
// it.
const (
	closedSessionsOf = `SELECT s.id, s.logbook_uuid, s.opened_at, i.started_at, i.ended_at
		FROM operating_session s
		JOIN operating_session_interval i ON i.session_id = s.id
			AND i.seq = (SELECT MAX(seq) FROM operating_session_interval WHERE session_id = s.id)
		WHERE s.closed_at IS NOT NULL AND s.logbook_uuid = ?1`

	closedSessionsUnreadableSQL = `SELECT COUNT(*) FROM operating_session s
		WHERE s.closed_at IS NOT NULL AND s.logbook_uuid = ?1
			AND NOT EXISTS (SELECT 1 FROM operating_session_interval i WHERE i.session_id = s.id)`

	// closedSessionListedSQL is whether a session (?2) is in the list.
	closedSessionListedSQL = `SELECT COUNT(*) FROM (` + closedSessionsOf + `) WHERE id = ?2`

	// closedSessionsSQL is a page of the list: at most ?3 sessions, from the
	// start when ?2 is "", otherwise those that follow session ?2 in the list's
	// order. The comparison is of the stored values, so a page begins exactly
	// where the one before it ended.
	closedSessionsSQL = `WITH listed AS (` + closedSessionsOf + `)
		SELECT l.id, l.logbook_uuid, l.opened_at, l.started_at, l.ended_at,
			EXISTS (SELECT 1 FROM operating_session_interval u WHERE u.session_id = l.id AND u.end_state = 'unconfirmed'),
			(SELECT COUNT(*) FROM operating_session_member m JOIN qso q ON q.id = m.qso_id
				WHERE m.session_id = l.id AND q.deleted_at IS NULL)
		FROM listed l
		WHERE ?2 = '' OR (l.started_at, l.id) < (SELECT a.started_at, a.id FROM listed a WHERE a.id = ?2)
		ORDER BY l.started_at DESC, l.id DESC
		LIMIT ?3`
)

// closedStart is where a page of Continue's list begins: after sessionID, or
// from the list's start when it is "". stale is a further page of a list that
// is not the one now in the file.
type closedStart struct {
	sessionID string
	stale     bool
}

// closedSessionsStart checks that the list can be read, and that a further
// page is of the list as it is in this snapshot.
func closedSessionsStart(ctx context.Context, tx *sql.Tx, h sessionHead, after *ClosedSessionsAfter) (closedStart, error) {
	var unreadable int
	if err := tx.QueryRowContext(ctx, closedSessionsUnreadableSQL, h.defaultUUID).Scan(&unreadable); err != nil {
		return closedStart{}, err
	}
	if unreadable > 0 {
		return closedStart{}, stderr.New("a closed operating session has no sitting: the list cannot be ordered or shown whole")
	}
	if after == nil {
		return closedStart{}, nil
	}
	if after.Generation != h.generation {
		return closedStart{stale: true}, nil
	}
	var listed int
	if err := tx.QueryRowContext(ctx, closedSessionListedSQL, h.defaultUUID, after.SessionID).Scan(&listed); err != nil {
		return closedStart{}, err
	}
	return closedStart{sessionID: after.SessionID, stale: listed == 0}, nil
}

// ClosedOperatingSessionsWithContext reads a page of Continue's list: at most
// limit closed sessions of the file's default logbook, with the generation, in
// one snapshot. The open session is never in it. Whether one of them can still
// be continued is decided again, inside the transaction, when it is chosen.
//
// With after nil the page is the list's first. Otherwise it is what follows
// that session, and only of the same list: when the generation has moved since
// (a session closed or continued), or the session named is no longer in the
// list, the answer is Stale and has no sessions. Pages of two different lists
// are never joined.
func (s *Service) ClosedOperatingSessionsWithContext(ctx context.Context, limit int, after *ClosedSessionsAfter) (ClosedSessions, error) {
	const op errors.Op = "sqlite.Service.ClosedOperatingSessionsWithContext"
	if limit < 1 {
		return ClosedSessions{}, errors.New(op).WithMsg("the limit must be at least 1")
	}
	if after != nil && after.SessionID == "" {
		return ClosedSessions{}, errors.New(op).WithMsg("a further page names the session it follows")
	}
	var out ClosedSessions
	err := s.readSnapshot(ctx, op, "read the closed operating sessions", func(ctx context.Context, tx *sql.Tx) error {
		h, err := (&sessionTx{ctx: ctx, tx: tx}).head()
		if err != nil {
			return err
		}
		out.Generation, out.DefaultLogbookUUID = h.generation, h.defaultUUID
		if h.defaultUUID == "" {
			// No default logbook: the list is empty. A further page cannot be
			// of an empty list, so it is stale and not "the end of the history".
			out.Stale = after != nil
			return nil
		}
		betweenSessionReads()
		from, err := closedSessionsStart(ctx, tx, h, after)
		if err != nil {
			return err
		}
		if out.Stale = from.stale; out.Stale {
			return nil
		}
		// One more than asked for, to say whether there are more.
		rows, err := tx.QueryContext(ctx, closedSessionsSQL, h.defaultUUID, from.sessionID, limit+1)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				c     ClosedSession
				ended sql.NullTime
			)
			if err := rows.Scan(&c.ID, &c.LogbookUUID, &c.OpenedAt, &c.LatestSittingStartedAt, &ended, &c.AnEndUnconfirmed, &c.ContactCount); err != nil {
				return err
			}
			if ended.Valid {
				t := ended.Time
				c.LatestSittingEndedAt = &t
			}
			out.Sessions = append(out.Sessions, c)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(out.Sessions) > limit {
			out.Sessions, out.More = out.Sessions[:limit], true
		}
		return nil
	})
	if err != nil {
		return ClosedSessions{}, err
	}
	return out, nil
}

// OperatingSessionHoldsQsoWithContext is the verdict an FT8 Ignore asks for (W-0029
// part 9; ADR 0100 §7): whether the session lifetime holds is open and holds a
// qualifying contact. A qualifying contact is a member of that session, not
// deleted, with call, band, mode and submode exactly as given; a contact with no
// submode has the empty one.
//
// The session is the open one only while lifetime holds it: the session the
// Session panel shows the app that operates FT8 (codex-334). Before the recovery
// answer the open session is an earlier lifetime's, and the panel shows the
// question, so its contacts do not count until Continue makes it this lifetime's.
// A session nobody holds is nobody's, and no lifetime ("") holds none. With no
// session open it answers false. One snapshot; it reads and changes nothing else.
func (s *Service) OperatingSessionHoldsQsoWithContext(ctx context.Context, lifetime, call, band, mode, submode string) (bool, error) {
	const op errors.Op = "sqlite.Service.OperatingSessionHoldsQsoWithContext"
	var holds bool
	err := s.readSnapshot(ctx, op, "read whether the operating session holds the contact", func(ctx context.Context, tx *sql.Tx) error {
		o, err := (&sessionTx{ctx: ctx, tx: tx}).open()
		if err != nil || o == nil || lifetime == "" || o.Holder != lifetime {
			return err
		}
		holds, err = models.Qsos(memberOf(o.ID),
			models.QsoWhere.Call.EQ(call),
			models.QsoWhere.Band.EQ(band),
			models.QsoWhere.Mode.EQ(mode),
			qm.Where("COALESCE(json_extract(additional_data, '$.submode'), '') = ?", submode),
		).Exists(ctx, tx)
		return err
	})
	if err != nil {
		return false, err
	}
	return holds, nil
}
