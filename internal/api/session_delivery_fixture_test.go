package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/ColonelBlimp/station-manager/internal/qsoservice"
	"github.com/ColonelBlimp/station-manager/internal/types"
	"github.com/ColonelBlimp/station-manager/internal/utils"
)

// The routes that email or export a selection of contacts (W-0029 part 8). The
// Logbook's email names no session and checks none. The Session's email and
// export name the open session, and serve a request only when that session is
// the one open, held by the app admitted now, and every contact named is its
// member. Today's tests of the email and the export run on the routes that serve
// them now (criterion A4): the email's on both, the export's on the Session's,
// the only one it has.
type deliveryRoute struct {
	name    string
	path    string
	session bool // the request names the open session
}

var (
	logbookEmailRoute  = deliveryRoute{name: "logbook", path: "/v1/session/email"}
	sessionEmailRoute  = deliveryRoute{name: "session", path: "/v1/operating-session/email", session: true}
	sessionExportRoute = deliveryRoute{name: "session", path: "/v1/operating-session/export", session: true}
)

// eachEmailRoute runs test on the Logbook's email route and on the Session's.
func eachEmailRoute(t *testing.T, test func(t *testing.T, route deliveryRoute)) {
	t.Helper()
	for _, route := range []deliveryRoute{logbookEmailRoute, sessionEmailRoute} {
		t.Run(route.name, func(t *testing.T) { test(t, route) })
	}
}

// deliveryFixture is a server ready for requests on one of those routes, sent as
// the fixture app sends them, through the whole handler chain. srv must have been
// through prepareApp (appTestServer and testServerWithMailer do it): the fixture
// app is admitted. Contacts go into "My Log", the first logbook and so the
// default.
//
// On a session route the default is also recorded in the archive file, live
// logging is connected to the session, and a session is opened for the fixture
// app as setup's first save opens one (openSessionAtSetup). A contact is then
// logged as the page logs a live one, and joins it.
type deliveryFixture struct {
	t       *testing.T
	srv     *Server
	route   deliveryRoute
	lbID    int64
	lbUUID  string // the default logbook a live submit asserts; "" on the Logbook's route
	session string // the open session a request names; "" on the Logbook's route
	n       int    // contacts made by missing
}

func newDeliveryFixture(t *testing.T, srv *Server, route deliveryRoute) *deliveryFixture {
	t.Helper()
	f := &deliveryFixture{t: t, srv: srv, route: route, lbID: createTestLogbook(t, srv, "My Log", "G4ABC")}
	if !route.session {
		return f
	}
	ctx := context.Background()
	id, uuid, err := srv.effectiveDefault(ctx)
	if err != nil || id != f.lbID || uuid == "" {
		t.Fatalf("the fixture's logbook %d is not the default: %d %q (err=%v)", f.lbID, id, uuid, err)
	}
	f.lbUUID = uuid
	if _, err := srv.db.EnsureArchiveIdentityWithContext(ctx, 0); err != nil {
		t.Fatalf("ensure the archive identity: %v", err)
	}
	if err := srv.db.SetArchiveDefaultLogbookWithContext(ctx, id); err != nil {
		t.Fatalf("record the default in the file: %v", err)
	}
	srv.ConnectSessionMembership()
	if err := srv.openSessionAtSetup(); err != nil {
		t.Fatalf("open the fixture app's session: %v", err)
	}
	st, err := srv.db.OperatingSessionStateWithContext(ctx, testAppLifetime)
	if err != nil || st.Open == nil || st.Open.Holder != testAppLifetime {
		t.Fatalf("the fixture app holds no session: %+v (err=%v)", st.Open, err)
	}
	f.session = st.Open.ID
	return f
}

// contact logs rec and returns the stored id and UUID. On a session route it is
// logged as a live contact, and is checked to have joined the open session.
func (f *deliveryFixture) contact(rec string) (int64, string) {
	f.t.Helper()
	if !f.route.session {
		return submitAndGetID(f.t, f.srv, f.lbID, rec)
	}
	req := withServedArchive(httptest.NewRequest(http.MethodPost, fmt.Sprintf("/v1/qso?logbook=%d", f.lbID), strings.NewReader(rec)))
	req.Header.Set("Content-Type", "application/x-adif")
	req.Header.Set(defaultLogbookHeader, f.lbUUID)
	w := httptest.NewRecorder()
	serveAsApp(f.srv, w, req)
	if w.Code != http.StatusCreated {
		f.t.Fatalf("a live submit: status = %d; body = %s", w.Code, w.Body.String())
	}
	var res qsoservice.SubmitResult
	if err := unmarshalJSON(w.Body.String(), &res); err != nil || res.ID < 1 || res.UUID == "" {
		f.t.Fatalf("decode the live submit's result from %s (err=%v)", w.Body.String(), err)
	}
	m, err := f.srv.db.OperatingSessionMembersWithContext(context.Background())
	if err != nil || m.SessionID != f.session || !slices.ContainsFunc(m.Members, func(q types.Qso) bool { return q.UUID == res.UUID }) {
		f.t.Fatalf("the live contact %s did not join the open session %s: %+v (err=%v)", res.UUID, f.session, m, err)
	}
	return res.ID, res.UUID
}

// distinct is testQsoADIF with another callsign, so that contacts do not dedupe.
func distinct(call string) string {
	return strings.Replace(testQsoADIF, "M0CMC", call, 1)
}

// missing is a contact a request names that cannot be delivered. On the Logbook's
// route it is a UUID never stored, as today's tests have it. On a session route
// it is a member deleted since: a UUID never stored is not a member, and is
// refused (codex-319 item 2), while a deleted member is still one and is
// reported as omitted (ADR 0095).
func (f *deliveryFixture) missing() string {
	f.t.Helper()
	if !f.route.session {
		return utils.NewUUIDv7()
	}
	f.n++
	_, uuid := f.contact(distinct(fmt.Sprintf("M%dDEL", f.n%10)))
	if w := deleteQso(f.t, f.srv, uuid); w.Code != http.StatusNoContent {
		f.t.Fatalf("delete %s: status = %d; body = %s", uuid, w.Code, w.Body.String())
	}
	return uuid
}

// post sends body to the route; postCtx with the request's context.
func (f *deliveryFixture) post(body string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.postCtx(context.Background(), body)
}

// postCtx sends body to the route through the whole handler chain, as the app
// sends it. On a session route the body names the open session, unless it names
// one itself or is not a JSON object.
func (f *deliveryFixture) postCtx(ctx context.Context, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	if f.route.session {
		body = namingSession(f.t, body, f.session)
	}
	req := withServedArchive(httptest.NewRequest(http.MethodPost, f.route.path, strings.NewReader(body)).WithContext(ctx))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	serveAsApp(f.srv, w, req)
	return w
}

// namingSession adds operating_session_id to a JSON object that has none. Every
// other member keeps its bytes as sent.
func namingSession(t *testing.T, body, session string) string {
	t.Helper()
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(body), &fields) != nil || fields == nil {
		return body
	}
	if _, named := fields["operating_session_id"]; named {
		return body
	}
	fields["operating_session_id"], _ = json.Marshal(session)
	out, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("name the session in %s: %v", body, err)
	}
	return string(out)
}
