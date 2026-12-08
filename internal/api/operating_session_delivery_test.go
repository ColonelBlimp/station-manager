package api

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ColonelBlimp/station-manager/internal/adif"
	"github.com/ColonelBlimp/station-manager/internal/database/sqlite"
	"github.com/ColonelBlimp/station-manager/internal/email"
	"github.com/ColonelBlimp/station-manager/internal/events"
	"github.com/ColonelBlimp/station-manager/internal/types"
	"github.com/ColonelBlimp/station-manager/internal/utils"
)

// W-0029 part 8 (ADR 0100 §7): the Session's email and export name the session.
// A request is served only when the session it names is open, held by the app
// admitted now, with no archive switch closing, and every contact it names is a
// member of that session. Otherwise it is refused whole, before any side effect:
// no mail, no backup, no stamp, no event, no file (criteria A2, A3; item 7,
// codex-320). The tests of what a served request does are today's tests, run on
// these routes (session_delivery_fixture_test.go).

// deliveryBed is a member bed whose daemon can send mail, to a fake SMTP server,
// with a reader of the qso.updated events it publishes.
type deliveryBed struct {
	*memberBed
	smtp    *apiSmtpFake
	updates <-chan events.Event
}

func newDeliveryBed(t *testing.T) *deliveryBed {
	t.Helper()
	b := &deliveryBed{memberBed: newMemberBed(t, true)}
	b.smtp = newAPISmtpFake(t)
	t.Cleanup(b.smtp.close)
	host, port := b.smtp.hostPort()
	// Before any request reaches the listeners, as adopt sets the clock.
	b.srv.mailer = email.New(types.SmtpConfig{
		Enabled: true, Host: host, Port: port, From: "f@x", TimeoutSec: 5,
	}, b.srv.logger)
	updates, cancel := b.srv.hub.Subscribe()
	t.Cleanup(cancel)
	b.updates = updates
	return b
}

// updatedSince is how many qso.updated events were published since the last call.
func (b *deliveryBed) updatedSince() int {
	n := 0
	for {
		select {
		case ev := <-b.updates:
			if ev.Name == events.NameQsoUpdated {
				n++
			}
		default:
			return n
		}
	}
}

type deliveredAnswer struct {
	status int
	code   string
	raw    []byte
	header http.Header
}

// deliveryBody is a selection's body: the uuids, the session it names ("" leaves
// the field out) and, on an email route, a recipient.
func (b *deliveryBed) deliveryBody(route deliveryRoute, session string, uuids []string) string {
	b.t.Helper()
	body := map[string]any{"uuids": uuids}
	if session != "" {
		body["operating_session_id"] = session
	}
	if strings.HasSuffix(route.path, "/email") {
		body["to"] = "manager@example.com"
	}
	raw, err := json.Marshal(body)
	if err != nil {
		b.t.Fatal(err)
	}
	return string(raw)
}

// deliver posts a selection to a route as a lifetime ("" for none).
func (b *deliveryBed) deliver(lifetime string, route deliveryRoute, session string, uuids ...string) deliveredAnswer {
	b.t.Helper()
	return b.deliverBody(lifetime, route.path, b.deliveryBody(route, session, uuids))
}

func (b *deliveryBed) deliverBody(lifetime, path, body string) deliveredAnswer {
	b.t.Helper()
	status, raw, h := b.appDo(b.t, b.c, lifetime, http.MethodPost, path, body)
	return answerOf(b.t, status, raw, h)
}

func answerOf(t *testing.T, status int, raw []byte, h http.Header) deliveredAnswer {
	t.Helper()
	a := deliveredAnswer{status: status, raw: raw, header: h}
	if status >= http.StatusBadRequest {
		a.code = errorCode(t, raw)
	}
	return a
}

// nothingDelivered fails unless nothing was delivered: no mail reached the SMTP
// server, no backup was written, none of uuids is stamped as emailed, and no
// qso.updated was published.
func (b *deliveryBed) nothingDelivered(what string, uuids ...string) {
	b.t.Helper()
	if body := b.smtp.capturedBody(); body != "" {
		b.t.Fatalf("%s: a mail reached the SMTP server", what)
	}
	if entries := readArchiveDir(b.t, b.srv); len(entries) != 0 {
		b.t.Fatalf("%s: exports/sent-adif holds %d file(s); want no backup", what, len(entries))
	}
	for _, u := range uuids {
		q, err := b.srv.db.FetchQsoByUUIDIncludingDeletedWithContext(context.Background(), u)
		if err == nil && q.SmFwrdByEmailStatus == adif.YesString {
			b.t.Fatalf("%s: %s is stamped as emailed", what, u)
		}
	}
	if n := b.updatedSince(); n != 0 {
		b.t.Fatalf("%s: %d qso.updated event(s) were published", what, n)
	}
}

// refused sends a selection and fails unless it is answered with status and
// code, and nothing was delivered.
func (b *deliveryBed) refused(what string, status int, code, lifetime string, route deliveryRoute, session string, uuids ...string) {
	b.t.Helper()
	b.updatedSince() // what came before is not this request's
	a := b.deliver(lifetime, route, session, uuids...)
	if a.status != status || a.code != code {
		b.t.Fatalf("%s: %d %s; want %d %s", what, a.status, a.raw, status, code)
	}
	if cd := a.header.Get("Content-Disposition"); cd != "" {
		b.t.Fatalf("%s: a refusal carries a file (%s)", what, cd)
	}
	b.nothingDelivered(what, uuids...)
}

// served fails unless a route served a selection whole: the export's file with
// its counts, or the email's sent list with each contact stamped.
func (b *deliveryBed) served(what string, route deliveryRoute, a deliveredAnswer, uuids ...string) {
	b.t.Helper()
	if a.status != http.StatusOK {
		b.t.Fatalf("%s: %d %s; want it served", what, a.status, a.raw)
	}
	n := strconv.Itoa(len(uuids))
	if !strings.HasSuffix(route.path, "/email") {
		got := [3]string{a.header.Get("X-SM-Requested-Count"), a.header.Get("X-SM-Exported-Count"), a.header.Get("X-SM-Omitted-Count")}
		if got != [3]string{n, n, "0"} || strings.Count(strings.ToUpper(string(a.raw)), "<EOR>") != len(uuids) {
			b.t.Fatalf("%s: counts %v and %d record(s); want all %s exported", what, got,
				strings.Count(strings.ToUpper(string(a.raw)), "<EOR>"), n)
		}
		return
	}
	var resp SessionEmailResponse
	if err := json.Unmarshal(a.raw, &resp); err != nil {
		b.t.Fatalf("%s: %v in %s", what, err, a.raw)
	}
	if !slices.Equal(resp.Sent, uuids) || len(resp.Omitted) != 0 {
		b.t.Fatalf("%s: sent %v, omitted %v; want %v sent", what, resp.Sent, resp.Omitted, uuids)
	}
	for _, u := range uuids {
		q, err := b.srv.db.FetchQsoByUUIDWithContext(context.Background(), u)
		if err != nil || q.SmFwrdByEmailStatus != adif.YesString {
			b.t.Fatalf("%s: %s is not stamped as emailed (err=%v)", what, u, err)
		}
	}
}

// openWithMember admits A and logs one live contact: the session A holds, and
// the contact's UUID.
func (b *deliveryBed) openWithMember() (session, member string) {
	b.t.Helper()
	b.mustBeAdmitted(lifeA)
	member = b.uuidOf(b.live(lifeA))
	v := b.view(lifeA)
	if v.State != sessionStateOpen || v.Session == nil || !v.Session.HeldByYou {
		b.t.Fatalf("the fixture: A reads %+v", v)
	}
	return v.Session.ID, member
}

var sessionRoutes = []deliveryRoute{sessionExportRoute, sessionEmailRoute}

func eachSessionRoute(t *testing.T, test func(t *testing.T, b *deliveryBed, route deliveryRoute)) {
	t.Helper()
	for _, route := range sessionRoutes {
		t.Run(route.path, func(t *testing.T) { test(t, newDeliveryBed(t), route) })
	}
}

// A2: the app that holds the open session is served its member.
func TestSessionDelivery_TheHolderOfTheOpenSessionIsServed(t *testing.T) {
	eachSessionRoute(t, func(t *testing.T, b *deliveryBed, route deliveryRoute) {
		session, m := b.openWithMember()
		b.served("A, naming its session", route, b.deliver(lifeA, route, session, m), m)
	})
}

// A3: one contact that is not a member of the named session refuses the whole
// selection, the session's own member with it: a UUID never stored, a contact in
// no session (a deliberate submit), and a contact of another session.
func TestSessionDelivery_ANonMemberRefusesTheWholeSelection(t *testing.T) {
	eachSessionRoute(t, func(t *testing.T, b *deliveryBed, route deliveryRoute) {
		_, earlier := b.openWithMember()
		if a := b.newAs(lifeA, b.view(lifeA).Generation); a.status != http.StatusOK {
			t.Fatalf("New: %d %s", a.status, a.raw)
		}
		session := b.view(lifeA).Session.ID
		m := b.uuidOf(b.live(lifeA))
		deliberate := b.log(lifeA, b.other, b.logbook)
		if deliberate.status != http.StatusCreated || b.memberOf(deliberate.id) != "" {
			t.Fatalf("the fixture: a deliberate submit %+v joined %q", deliberate, b.memberOf(deliberate.id))
		}
		for _, odd := range []struct{ name, uuid string }{
			{"a UUID never stored", utils.NewUUIDv7()},
			{"a contact in no session", b.uuidOf(deliberate.id)},
			{"a contact of another session", earlier},
		} {
			b.refused(odd.name, http.StatusConflict, "not_session_member", lifeA, route, session, m, odd.uuid)
		}
		b.served("the member alone", route, b.deliver(lifeA, route, session, m), m)
	})
}

// A3, A5: a session that is not the open one is refused as changed: one closed
// before the request (by New, here) and an id no session has. That is decided
// before membership: a closed session named with a contact of no session is
// refused as changed, not as a non-member.
func TestSessionDelivery_ASessionNotOpenIsRefused(t *testing.T) {
	eachSessionRoute(t, func(t *testing.T, b *deliveryBed, route deliveryRoute) {
		first, m := b.openWithMember()
		if a := b.newAs(lifeA, b.view(lifeA).Generation); a.status != http.StatusOK {
			t.Fatalf("New: %d %s", a.status, a.raw)
		}
		changed := operatingSessionChanged
		b.refused("the session New closed", http.StatusConflict, changed, lifeA, route, first, m)
		b.refused("a session that does not exist", http.StatusConflict, changed, lifeA, route, utils.NewUUIDv7(), m)
		b.refused("a closed session with a contact of no session", http.StatusConflict, changed, lifeA, route, first, m, utils.NewUUIDv7())
	})
}

// A3: the session is named on every request, and as a session's id.
func TestSessionDelivery_TheSessionMustBeNamed(t *testing.T) {
	eachSessionRoute(t, func(t *testing.T, b *deliveryBed, route deliveryRoute) {
		_, m := b.openWithMember()
		b.refused("no session named", http.StatusBadRequest, "missing_required_field", lifeA, route, "", m)
		b.refused("not a session id", http.StatusBadRequest, "invalid_field_value", lifeA, route, "not-a-session", m)
	})
}

// Item 7 (codex-320): while the recovery question waits, the session left open
// by the earlier app is not the open session for this, for either app. The
// state read tells A that its session is open (sessionResponse names the state
// for the caller), so a rule read from that answer would serve A.
func TestSessionDelivery_WhileTheRecoveryQuestionWaitsNeitherAppIsServed(t *testing.T) {
	eachSessionRoute(t, func(t *testing.T, b *deliveryBed, route deliveryRoute) {
		session, m := b.openWithMember()
		b.mustBeAdmitted(lifeB)
		q := b.view(lifeB)
		if q.State != sessionStateRecoveryPending || q.Session == nil || q.Session.ID != session {
			t.Fatalf("the fixture: B reads %+v; want the recovery question", q)
		}
		if a := b.view(lifeA); a.State != sessionStateOpen {
			t.Fatalf("the fixture: A reads %s; this test is of the case where A is told it is open", a.State)
		}
		changed := operatingSessionChanged
		b.refused("B, its question unanswered", http.StatusConflict, changed, lifeB, route, session, m)
		b.refused("A, replaced", http.StatusConflict, changed, lifeA, route, session, m)

		if a := b.continueAs(lifeB, q.Generation, session); a.status != http.StatusOK {
			t.Fatalf("B's Continue: %d %s", a.status, a.raw)
		}
		b.served("B, after its Continue", route, b.deliver(lifeB, route, session, m), m)
	})
}

// Item 7 (codex-320): after New answers the question, the session it closed is
// refused, to either app.
func TestSessionDelivery_AfterNewTheSessionItClosedIsRefused(t *testing.T) {
	eachSessionRoute(t, func(t *testing.T, b *deliveryBed, route deliveryRoute) {
		session, m := b.openWithMember()
		b.mustBeAdmitted(lifeB)
		if a := b.newAs(lifeB, b.view(lifeB).Generation); a.status != http.StatusOK {
			t.Fatalf("B's New: %d %s", a.status, a.raw)
		}
		changed := operatingSessionChanged
		b.refused("B, naming the session its New closed", http.StatusConflict, changed, lifeB, route, session, m)
		b.refused("A", http.StatusConflict, changed, lifeA, route, session, m)
	})
}

// Item 7 (codex-320): an ordinary daemon restart with A still running. A keeps
// its session, no question is asked, and A is served: before its shell has
// admitted it again, when the new process has admitted nobody and the state
// read names the session open for A alone (sessionResponse), and after. In that
// window no other lifetime, and no request without one, is served.
func TestSessionDelivery_AfterARestartTheAppThatHoldsTheSessionIsServed(t *testing.T) {
	eachSessionRoute(t, func(t *testing.T, b *deliveryBed, route deliveryRoute) {
		activation := utils.NewUUIDv7()
		b.srv.db.SetServedActivation(activation)
		session, m := b.openWithMember()
		b.restart()
		b.startsAgain(activation)
		if v := b.view(lifeA); v.State != sessionStateOpen || v.Session == nil || v.Session.ID != session {
			t.Fatalf("A, before it is admitted again, reads %+v; want its session open", v)
		}
		changed := operatingSessionChanged
		b.refused("B, never admitted, before A is admitted again", http.StatusConflict, changed, lifeB, route, session, m)
		b.refused("no lifetime, before A is admitted again", http.StatusConflict, changed, "", route, session, m)
		b.served("A, before it is admitted again", route, b.deliver(lifeA, route, session, m), m)

		b.mustBeAdmitted(lifeA)
		if v := b.view(lifeA); v.State != sessionStateOpen || v.Session == nil || v.Session.ID != session {
			t.Fatalf("A admitted again reads %+v; want its session, no question", v)
		}
		b.served("A, admitted again", route, b.deliver(lifeA, route, session, m), m)
	})
}

// startsAgain is the session's step of the new process's start
// (CheckOperatingSessionAtStartWithContext), on an ordinary restart: the same
// archive, served under the activation it was arrived at under. It closes
// nothing.
func (b *deliveryBed) startsAgain(activation string) {
	b.t.Helper()
	b.srv.db.SetServedActivation(activation)
	_, outcome, err := b.srv.db.CheckOperatingSessionAtStartWithContext(context.Background(), time.Now())
	if err != nil || outcome != sqlite.SessionUnchanged {
		b.t.Fatalf("the start's test of an ordinary restart: %q (err=%v); want it to change nothing", outcome, err)
	}
}

// codex-321 item 1: a start whose own test could not close the session. The
// start logs it and goes on, and the admission closes the session before it
// admits an app (cmd/smd startOperatingSession); until then nobody has been
// admitted. The session is owed a close, by an arrival or by a later default,
// and is served to nobody, its holder included: the restart's exception is for
// a session that the start's test let stand.
func TestSessionDelivery_ASessionTheStartCouldNotCloseIsServedToNobody(t *testing.T) {
	for _, owed := range owedCloses {
		t.Run(owed.name, func(t *testing.T) {
			eachSessionRoute(t, func(t *testing.T, b *deliveryBed, route deliveryRoute) {
				session, m := b.startCouldNotClose(owed.owe)
				b.refused("A, the session's holder", http.StatusConflict, operatingSessionChanged, lifeA, route, session, m)
				b.refused("B", http.StatusConflict, operatingSessionChanged, lifeB, route, session, m)
			})
		})
	}
}

// codex-322: the state read agrees with the routes. A session the start's own
// test owed a close, and could not close, is shown to nobody, its holder
// included: the read answers 503 operating_session_close_owed, which the page
// treats as a failed read, holding its actions, and which names only the archive
// and generation read, for the shell's exit (codex-323). The file becoming
// writable again does not end that, since a transaction must make the close;
// the admission that follows makes it. An ordinary restart still shows the
// holder its session (TestSessionDelivery_AfterARestartTheAppThatHoldsTheSessionIsServed).
func TestSessionRead_ASessionTheStartCouldNotCloseIsShownToNobody(t *testing.T) {
	for _, owed := range owedCloses {
		t.Run(owed.name, func(t *testing.T) {
			b := newDeliveryBed(t)
			session, _ := b.startCouldNotClose(owed.owe)
			b.owedRead("A, the session's holder", lifeA)
			b.owedRead("B", lifeB)
			b.owedRead("a reader with no lifetime", "")

			b.exec(`DROP TRIGGER refuse_close`)
			b.owedRead("A, with the file writable again", lifeA)

			b.mustBeAdmitted(lifeA)
			if v := b.view(lifeA); v.Session != nil && v.Session.ID == session {
				t.Fatalf("A, admitted, reads %+v; want the owed session closed", v.Session)
			}
		})
	}
}

// codex-323: the desktop reads the state to report its exit, and sends the exit
// at the archive and generation it read (desktop/src/closing.mjs, reportExit).
// A close owed to the open session must not keep an exit from the daemon, which
// decides it (exitOperatingSession): while the close is owed nobody has been
// admitted, so A, which holds the session, is refused for good, and B, which
// holds none, is acknowledged. Neither touches the owed session. This is the
// shell's sequence, read then exit, once the fault has cleared.
func TestSessionRead_AnOwedCloseStillLetsEachAppReportItsExit(t *testing.T) {
	for _, owed := range owedCloses {
		t.Run(owed.name, func(t *testing.T) {
			b := newDeliveryBed(t)
			session, _ := b.startCouldNotClose(owed.owe)
			if status, _ := b.admitted(lifeB); status == http.StatusOK {
				t.Fatal("the fixture: B was admitted while the close could not be made")
			}
			b.exec(`DROP TRIGGER refuse_close`)

			exit := func(what, lifetime string) exitAnswer {
				t.Helper()
				archive, generation := b.owedRead(what, lifetime)
				return b.exitAs(lifetime, generation, archive)
			}
			if a := exit("A, closing", lifeA); a.status != http.StatusConflict || a.code != operatingSessionExitNotCurrent {
				t.Fatalf("A's exit: %+v; want 409 %s", a, operatingSessionExitNotCurrent)
			}
			if a := exit("B, closing", lifeB); a.status != http.StatusOK || a.AlreadyRecorded {
				t.Fatalf("B's exit: %+v; want 200, recorded now", a)
			}
			if b.exitRecorded(lifeA) || !b.exitRecorded(lifeB) {
				t.Fatalf("exits recorded: A %v, B %v; want B's only", b.exitRecorded(lifeA), b.exitRecorded(lifeB))
			}
			if n := b.count(`SELECT COUNT(*) FROM operating_session WHERE id = ? AND closed_at IS NULL`, session); n != 1 {
				t.Fatal("an exit closed the owed session")
			}
			b.owedRead("A, after both exits", lifeA)
		})
	}
}

// owedRead fails the test unless the state read refuses the session as owed a
// close, and names only the archive and generation it read, for the shell's
// exit (codex-323). It returns them.
func (b *deliveryBed) owedRead(what, lifetime string) (archive string, generation int64) {
	b.t.Helper()
	status, body, _ := b.appDo(b.t, b.c, lifetime, http.MethodGet, "/v1/operating-session", "")
	if status != http.StatusServiceUnavailable || errorCode(b.t, body) != operatingSessionCloseOwed {
		b.t.Fatalf("%s reads %d %s; want 503 %s", what, status, body, operatingSessionCloseOwed)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		b.t.Fatalf("%s: %v in %s", what, err, body)
	}
	if keys := slices.Sorted(maps.Keys(fields)); !slices.Equal(keys, []string{"archive_id", "code", "generation", "message", "op"}) {
		b.t.Fatalf("%s reads %s; want the error with the archive and generation, and nothing of the session", what, body)
	}
	if json.Unmarshal(fields["archive_id"], &archive) != nil || archive != b.srv.servedArchiveID {
		b.t.Fatalf("%s reads the archive %s; want %s", what, fields["archive_id"], b.srv.servedArchiveID)
	}
	want := b.file(lifetime).Generation
	if json.Unmarshal(fields["generation"], &generation) != nil || generation != want {
		b.t.Fatalf("%s reads the generation %s; want %d", what, fields["generation"], want)
	}
	return archive, generation
}

// owedCloses are the two ways the start's own test owes the open session a
// close: an arrival under another activation, and a later default.
var owedCloses = []struct {
	name string
	owe  func(b *deliveryBed)
}{
	{"an arrival", func(b *deliveryBed) { b.srv.db.SetServedActivation(utils.NewUUIDv7()) }},
	{"a later default", func(b *deliveryBed) {
		b.srv.db.SetServedActivation(b.arrivedUnder())
		b.exec(`UPDATE archive_metadata SET default_epoch = default_epoch + 1 WHERE singleton = 1`)
	}},
}

// startCouldNotClose opens A's session with a member, restarts, owes the
// session a close, and has the start's test fail to make it: a trigger,
// refuse_close, refuses the close as a file that cannot be written would. The
// session is left open, and nobody has been admitted.
func (b *deliveryBed) startCouldNotClose(owe func(b *deliveryBed)) (session, member string) {
	b.t.Helper()
	b.srv.db.SetServedActivation(utils.NewUUIDv7())
	session, member = b.openWithMember()
	b.restart()
	owe(b)
	b.exec(`CREATE TRIGGER refuse_close BEFORE UPDATE ON operating_session
		BEGIN SELECT RAISE(ABORT, 'the test refuses the close'); END`)
	if _, _, err := b.srv.db.CheckOperatingSessionAtStartWithContext(context.Background(), time.Now()); err == nil {
		b.t.Fatal("the fixture: the start's test did not fail")
	}
	if n := b.count(`SELECT COUNT(*) FROM operating_session WHERE id = ? AND closed_at IS NULL`, session); n != 1 {
		b.t.Fatalf("the fixture: session %s is not open after the failed test", session)
	}
	return session, member
}

// arrivedUnder is the activation the file was last arrived at under.
func (b *deliveryBed) arrivedUnder() string {
	b.t.Helper()
	var arrived string
	if err := b.raw.QueryRow(`SELECT arrived_activation FROM archive_metadata WHERE singleton = 1`).Scan(&arrived); err != nil {
		b.t.Fatal(err)
	}
	return arrived
}

// Item 7 (codex-320): a session a live contact opened with no app running is
// held by nobody. It is refused, to a lifetime or to none, until an app has
// answered its question.
func TestSessionDelivery_ASessionHeldByNobodyIsRefused(t *testing.T) {
	eachSessionRoute(t, func(t *testing.T, b *deliveryBed, route deliveryRoute) {
		id := b.live("")
		session := b.memberOf(id)
		if session == "" || b.holderOf(session) != "" {
			t.Fatalf("the fixture: the contact joined %q, held by %q; want a session held by nobody", session, b.holderOf(session))
		}
		m := b.uuidOf(id)
		changed := operatingSessionChanged
		b.refused("no lifetime", http.StatusConflict, changed, "", route, session, m)
		b.refused("a lifetime never admitted", http.StatusConflict, changed, lifeA, route, session, m)
	})
}

// Item 7 (codex-320): every selected member deleted. The question is answered
// first: before Continue the request is refused as changed; after it, the same
// selection meets 400 no_qsos, as today, with nothing delivered.
func TestSessionDelivery_EveryMemberDeleted(t *testing.T) {
	eachSessionRoute(t, func(t *testing.T, b *deliveryBed, route deliveryRoute) {
		session, m := b.openWithMember()
		if w := deleteQso(t, b.srv, m); w.Code != http.StatusNoContent {
			t.Fatalf("delete: %d %s", w.Code, w.Body.String())
		}
		b.mustBeAdmitted(lifeB)
		q := b.view(lifeB)
		if q.State != sessionStateRecoveryPending {
			t.Fatalf("the fixture: B reads %s; want the recovery question", q.State)
		}
		b.refused("B, its question unanswered", http.StatusConflict, operatingSessionChanged, lifeB, route, session, m)
		if a := b.continueAs(lifeB, q.Generation, session); a.status != http.StatusOK {
			t.Fatalf("B's Continue: %d %s", a.status, a.raw)
		}
		b.refused("B, after its Continue", http.StatusBadRequest, "no_qsos", lifeB, route, session, m)
	})
}

// A5: the same session opened again (New, then Continue naming it) is served:
// its members are still its members.
func TestSessionDelivery_TheSameSessionContinuedIsServed(t *testing.T) {
	eachSessionRoute(t, func(t *testing.T, b *deliveryBed, route deliveryRoute) {
		session, m := b.openWithMember()
		if a := b.newAs(lifeA, b.view(lifeA).Generation); a.status != http.StatusOK {
			t.Fatalf("New: %d %s", a.status, a.raw)
		}
		if a := b.continueAs(lifeA, b.view(lifeA).Generation, session); a.status != http.StatusOK {
			t.Fatalf("Continue: %d %s", a.status, a.raw)
		}
		if v := b.view(lifeA); v.Session == nil || v.Session.ID != session {
			t.Fatalf("the fixture: A reads %+v; want its first session open again", v)
		}
		b.served("the session continued", route, b.deliver(lifeA, route, session, m), m)
	})
}

// A5: the check and the delivery are not one transaction, and need not be: no
// member ever leaves a session. A close after the check (New, here) does not
// stop the selection that passed it. The check has let go of the admission's
// order before anything is fetched, so the close is not held up behind a send.
func TestSessionDelivery_ACloseAfterTheCheckDeliversTheSelection(t *testing.T) {
	eachSessionRoute(t, func(t *testing.T, b *deliveryBed, route deliveryRoute) {
		session, m := b.openWithMember()
		generation := b.view(lifeA).Generation
		a := &b.srv.admission
		checked, release := make(chan bool, 2), make(chan struct{})
		var once sync.Once
		let := func() { once.Do(func() { close(release) }) }
		defer let() // a request left waiting by a failure is let go
		b.srv.sessionSelectionChecked = func() {
			free := a.mu.TryLock()
			if free {
				a.mu.Unlock()
			}
			checked <- free
			if free {
				<-release
			}
		}
		defer func() { b.srv.sessionSelectionChecked = nil }()

		r := b.acceptable(t, true, http.MethodPost, route.path, b.cred)
		r.Header.Set(appLifetimeHeader, lifeA)
		body := b.deliveryBody(route, session, []string{m})
		r.Body = io.NopCloser(strings.NewReader(body))
		r.ContentLength = int64(len(body))
		r.Header.Set("Content-Type", "application/json")
		type result struct {
			resp *http.Response
			raw  []byte
			err  error
		}
		done := make(chan result, 1)
		go func() {
			resp, err := b.c.Do(r)
			if err != nil {
				done <- result{err: err}
				return
			}
			defer func() { _ = resp.Body.Close() }()
			raw, err := io.ReadAll(resp.Body)
			done <- result{resp: resp, raw: raw, err: err}
		}()

		select {
		case free := <-checked:
			if !free {
				t.Fatal("the check still held the admission's order when the fetch began")
			}
		case res := <-done:
			t.Fatalf("answered before passing the check: %v %v %s", res.err, res.resp, res.raw)
		case <-time.After(10 * time.Second):
			t.Fatal("the request never passed the check")
		}
		closed := b.newAs(lifeA, generation)
		let()
		if closed.status != http.StatusOK || closed.view.Session == nil || closed.view.Session.ID == session {
			t.Fatalf("New after the check: %d %s; want the session closed and another opened", closed.status, closed.raw)
		}
		var res result
		select {
		case res = <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("the request never finished")
		}
		if res.err != nil {
			t.Fatal(res.err)
		}
		b.served("a close after the check", route, answerOf(t, res.resp.StatusCode, res.raw, res.resp.Header), m)
	})
}

// codex-321 item 2: the time the check waits for the admission's order (an
// exit draining its completions, an admission) is not taken from the send's. A
// successful send must stay reportable (session_email_deadline_test.go), so
// the response's write deadline, and the stamp's budget within it, run from
// when the check has passed, however long the order was held before it.
func TestSessionDelivery_AWaitForTheOrderLeavesTheSendItsWholeBudget(t *testing.T) {
	b := newDeliveryBed(t)
	session, m := b.openWithMember()
	markBy := make(chan time.Time, 1)
	b.srv.sessionMarkContext = func(parent context.Context, deadline time.Time) (context.Context, context.CancelFunc) {
		markBy <- deadline
		return context.WithDeadline(parent, deadline)
	}
	release := b.srv.HoldSessionOrder()
	var once sync.Once
	letGo := func() { once.Do(release) }
	defer letGo()

	r := b.acceptable(t, true, http.MethodPost, sessionEmailRoute.path, b.cred)
	r.Header.Set(appLifetimeHeader, lifeA)
	body := b.deliveryBody(sessionEmailRoute, session, []string{m})
	r.Body = io.NopCloser(strings.NewReader(body))
	r.ContentLength = int64(len(body))
	r.Header.Set("Content-Type", "application/json")
	w := orderWatch(t, admissionReadsOrder)
	answer := b.sent(r)
	shutOut(w, "the email's check", answer)
	freed := time.Now()
	letGo()

	saw := finished(t, "the email", answer)
	if saw.err != nil || saw.status != http.StatusOK {
		t.Fatalf("the email after the wait: %v %d %s; want it sent", saw.err, saw.status, saw.body)
	}
	got := finished(t, "the stamp's budget", markBy)
	want := freed.Add(b.srv.mailer.Timeout() + sessionEmailResponseMargin - sessionEmailResponseReserve)
	if got.Before(want) {
		t.Fatalf("the stamp's budget ends %v after the order was free; want at least %v: the wait was taken from the send",
			got.Sub(freed), want.Sub(freed))
	}
}

// codex-321 (choice 6): a request whose caller has gone while its check waited
// for the order reads nothing and delivers nothing, and is answered 503
// request_abandoned, for the access log: nobody is there to read it.
func TestSessionDelivery_ARequestGivenUpOnWhileItWaitsDeliversNothing(t *testing.T) {
	eachSessionRoute(t, func(t *testing.T, b *deliveryBed, route deliveryRoute) {
		session, m := b.openWithMember()
		handle := b.srv.handleOperatingSessionExport
		if route == sessionEmailRoute {
			handle = b.srv.handleOperatingSessionEmail
		}
		release := b.srv.HoldSessionOrder()
		var once sync.Once
		letGo := func() { once.Do(release) }
		defer letGo()

		ctx, giveUp := context.WithCancel(context.Background())
		defer giveUp()
		r := httptest.NewRequest(http.MethodPost, route.path,
			strings.NewReader(b.deliveryBody(route, session, []string{m}))).WithContext(ctx)
		r.Header.Set("Content-Type", "application/json")
		gone := httptest.NewRecorder()
		done := make(chan struct{})
		w := orderWatch(t, admissionReadsOrder)
		go func() {
			defer close(done)
			handle(gone, r)
		}()
		shutOut(w, "the check", done)
		b.updatedSince()
		giveUp()
		arrived(t, "the request to return once its caller had gone", done)
		letGo()
		if gone.Code != http.StatusServiceUnavailable || errorCode(t, gone.Body.Bytes()) != requestAbandoned {
			t.Fatalf("a request given up on was answered %d %s; want 503 %s", gone.Code, gone.Body.String(), requestAbandoned)
		}
		if cd := gone.Header().Get("Content-Disposition"); cd != "" {
			t.Fatalf("a request given up on carries a file (%s)", cd)
		}
		b.nothingDelivered("a request given up on", m)
	})
}

// An archive switch closes the session. In its closing phase nothing is served.
//
// The archive manager holds the live-entry seal through the phase, so no
// contact can open another session in it. This bed's switch does not take the
// seal: a live contact here opens one, held by A, and the phase alone must
// still refuse it (the closing clause of sessionDeliverable, as the state read
// names the phase before anything else).
func TestSessionDelivery_DuringAnArchiveSwitchNothingIsServed(t *testing.T) {
	eachSessionRoute(t, func(t *testing.T, b *deliveryBed, route deliveryRoute) {
		session, m := b.openWithMember()
		if err := b.switchClose(); err != nil {
			t.Fatal(err)
		}
		changed := operatingSessionChanged
		b.refused("the session the switch closed", http.StatusConflict, changed, lifeA, route, session, m)

		id := b.live(lifeA)
		opened := b.memberOf(id)
		if opened == "" || opened == session || b.holderOf(opened) != lifeA {
			t.Fatalf("the fixture: a live contact in the phase joined %q held by %q; want a new session held by A",
				opened, b.holderOf(opened))
		}
		b.refused("a session opened in the phase", http.StatusConflict, changed, lifeA, route, opened, b.uuidOf(id))
	})
}

// A database that cannot read the membership stops the delivery as a fetch
// failure, the fetch's own code (codex-319 item 4). Not a 503: the page reads
// every 503 from the email as SMTP not configured.
func TestSessionDelivery_AnUnreadableMembershipIsAFetchFailure(t *testing.T) {
	eachSessionRoute(t, func(t *testing.T, b *deliveryBed, route deliveryRoute) {
		session, m := b.openWithMember()
		b.exec(`ALTER TABLE operating_session_member RENAME TO operating_session_member_hidden`)
		defer b.exec(`ALTER TABLE operating_session_member_hidden RENAME TO operating_session_member`)
		b.refused("the membership unreadable", http.StatusInternalServerError, "fetch_failed", lifeA, route, session, m)
	})
}

// A6: a refusal is logged with its code and counts, and nothing else: no
// contact, no session, no recipient.
func TestSessionDelivery_ARefusalIsLoggedWithItsCodeAndCountsOnly(t *testing.T) {
	b := newDeliveryBed(t)
	session, m := b.openWithMember()
	stranger := utils.NewUUIDv7()
	b.refused("a non-member", http.StatusConflict, "not_session_member", lifeA, sessionEmailRoute, session, m, stranger)

	var found []map[string]any
	for _, line := range strings.Split(b.exitBed.log.String(), "\n") {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) == nil && rec["message"] == "session email refused" {
			found = append(found, rec)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d refusal record(s); want 1:\n%s", len(found), b.exitBed.log.String())
	}
	rec := found[0]
	if rec["code"] != "not_session_member" || rec["requested"] != float64(2) || rec["not_members"] != float64(1) {
		t.Fatalf("the refusal record is %v; want its code, 2 requested and 1 not a member", rec)
	}
	line, _ := json.Marshal(rec)
	for _, secret := range []string{m, stranger, session, "manager@example.com", "example.com"} {
		if strings.Contains(string(line), secret) {
			t.Fatalf("the refusal record names %q: %s", secret, line)
		}
	}
}

// C1: the Logbook's email of selected contacts checks no session. A contact in no
// session and one of an earlier session are sent and stamped, from a request
// with no lifetime, as before part 8.
func TestSessionDelivery_TheLogbookEmailChecksNoSession(t *testing.T) {
	b := newDeliveryBed(t)
	_, earlier := b.openWithMember()
	if a := b.newAs(lifeA, b.view(lifeA).Generation); a.status != http.StatusOK {
		t.Fatalf("New: %d %s", a.status, a.raw)
	}
	deliberate := b.log(lifeA, b.other, b.logbook)
	if deliberate.status != http.StatusCreated || b.memberOf(deliberate.id) != "" {
		t.Fatalf("the fixture: a deliberate submit %+v joined %q", deliberate, b.memberOf(deliberate.id))
	}
	loose := b.uuidOf(deliberate.id)
	b.served("the Logbook's email", logbookEmailRoute, b.deliver("", logbookEmailRoute, "", earlier, loose), earlier, loose)
}

// D1: POST /v1/session/export is retired. Its one caller moved to the Session's
// route; the old route is answered 404 and writes nothing.
func TestSessionDelivery_TheOldExportRouteIsRetired(t *testing.T) {
	b := newDeliveryBed(t)
	_, m := b.openWithMember()
	a := b.deliverBody(lifeA, "/v1/session/export", `{"uuids":["`+m+`"]}`)
	if a.status != http.StatusNotFound || a.code != "not_found" {
		t.Fatalf("POST /v1/session/export: %d %s; want 404 not_found", a.status, a.raw)
	}
	b.nothingDelivered("the retired route", m)
}
