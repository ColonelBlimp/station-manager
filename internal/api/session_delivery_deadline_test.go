package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ColonelBlimp/station-manager/internal/types"
	"github.com/ColonelBlimp/station-manager/internal/utils"
)

// codex-322: a request on the Session's routes can wait for the admission's
// order (an exit draining its completions, an admission under way) for longer
// than a write deadline armed before the wait. The wait is the caller's, and
// ends when the caller goes (TestSessionDelivery_ARequestGivenUpOnWhileItWaitsDeliversNothing).
// The answer that follows it, a refusal or a delivery, must still reach a
// caller that stayed. Go does not extend a response's write deadline once it
// has passed (net/http, ResponseController.SetWriteDeadline), so no deadline
// may run through the wait, and the route's own budget is armed from its end,
// before anything is written.
//
// Each case runs on the daemon's transport, HTTP/1.1 over TLS, and on HTTP/2,
// where Go enforces that rule: there a deadline that has passed has already
// reset the stream.
func TestSessionDelivery_AnAnswerAfterALongWaitReachesTheCaller(t *testing.T) {
	for _, route := range sessionRoutes {
		for _, outcome := range []string{"refused", "served"} {
			for _, proto := range []string{"HTTP/1.1", "HTTP/2"} {
				t.Run(route.path+"/"+outcome+"/"+proto, func(t *testing.T) {
					testAnAnswerAfterALongWait(t, route, outcome == "served", proto == "HTTP/2")
				})
			}
		}
	}
}

// waitSocketWriteTimeout is the socket's own write deadline, armed by net/http
// when it has read the request's headers.
const waitSocketWriteTimeout = 500 * time.Millisecond

func testAnAnswerAfterALongWait(t *testing.T, route deliveryRoute, served, h2 bool) {
	fake := newAPISmtpFake(t)
	defer fake.close()
	host, port := fake.hostPort()
	srv := testServerWithMailer(t, types.SmtpConfig{
		Enabled: true, Host: host, Port: port, From: "f@x", TimeoutSec: 1,
	})
	// The email's own budget is short here, the mailer's second and this
	// margin, so that a wait can outlast it. The stamp is given the time it
	// needs: its budget is not what is tested.
	srv.sessionEmailMargin = time.Second
	srv.sessionMarkContext = func(parent context.Context, _ time.Time) (context.Context, context.CancelFunc) {
		return context.WithCancel(parent)
	}
	budget := srv.httpServer.WriteTimeout // the export's: the listener's
	before := waitSocketWriteTimeout      // the longest deadline the wait must outlast
	if route == sessionEmailRoute {
		budget = srv.sessionEmailBudget()
		before = budget
	}
	if budget <= 0 {
		t.Fatalf("the fixture: the route's response budget is %v", budget)
	}
	f := newDeliveryFixture(t, srv, route)
	_, uuid := f.contact(testQsoADIF)

	deadlines := &deadlineLog{}
	ts := appSocket(t, srv, func(ts *httptest.Server) {
		ts.Config.WriteTimeout = waitSocketWriteTimeout
		ts.EnableHTTP2 = h2
		inner := ts.Config.Handler
		ts.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			inner.ServeHTTP(&deadlineWriter{ResponseWriter: w, log: deadlines}, r)
		})
	})

	named := f.session
	if !served {
		named = utils.NewUUIDv7() // not the open session: refused before anything is fetched
	}
	fields := map[string]any{"uuids": []string{uuid}, "operating_session_id": named}
	if route == sessionEmailRoute {
		fields["to"] = "manager@example.com"
	}
	body, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, ts.URL+route.path, strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", ts.URL)
	appHeaders(req.Header)
	withServedArchive(req)

	release := srv.HoldSessionOrder()
	var once sync.Once
	letGo := func() { once.Do(release) }
	defer letGo()
	w := orderWatch(t, admissionReadsOrder)
	sentAt := time.Now()
	answer := socketAnswer(ts.Client(), req)
	shutOut(w, "the check", answer)
	// Only time makes a deadline pass: the order is held until every deadline
	// armed before the wait has.
	time.Sleep(time.Until(sentAt.Add(before + 300*time.Millisecond)))
	freed := time.Now()
	letGo()

	got := finished(t, "the answer after the wait", answer)
	if got.err != nil {
		t.Fatalf("the caller stayed through the wait and never got its answer: %v", got.err)
	}
	if want := map[bool]int{false: 1, true: 2}[h2]; got.protoMajor != want {
		t.Fatalf("the fixture: answered over HTTP/%d; want HTTP/%d", got.protoMajor, want)
	}
	if served {
		answeredWhole(t, route, got, uuid)
	} else {
		if got.status != http.StatusConflict || errorCode(t, got.body) != operatingSessionChanged {
			t.Fatalf("refused after the wait: %d %s; want 409 %s", got.status, got.body, operatingSessionChanged)
		}
		if fake.capturedBody() != "" || len(readArchiveDir(t, srv)) != 0 || got.header.Get("Content-Disposition") != "" {
			t.Fatal("a refusal after the wait delivered something")
		}
	}
	armed, began := deadlines.whenAnswerBegan()
	if began && armed.IsZero() {
		t.Fatalf("the answer began with no write deadline; want the route's budget, %v, from the end of the wait", budget)
	}
	if !began || armed.Before(freed.Add(budget)) {
		t.Fatalf("the answer began with its write deadline %v after the wait ended (began=%v); want the route's budget, %v, from the end of the wait",
			armed.Sub(freed), began, budget)
	}
}

// answeredWhole fails unless the answer delivered the one contact: the export's
// file, or the email's report of it sent.
func answeredWhole(t *testing.T, route deliveryRoute, got socketSaw, uuid string) {
	t.Helper()
	if got.status != http.StatusOK {
		t.Fatalf("served after the wait: %d %s", got.status, got.body)
	}
	if route == sessionExportRoute {
		if got.header.Get("X-SM-Exported-Count") != "1" || strings.Count(strings.ToUpper(string(got.body)), "<EOR>") != 1 {
			t.Fatalf("the export after the wait: exported %q, %s", got.header.Get("X-SM-Exported-Count"), got.body)
		}
		return
	}
	var resp SessionEmailResponse
	if err := json.Unmarshal(got.body, &resp); err != nil || !slices.Equal(resp.Sent, []string{uuid}) {
		t.Fatalf("the email after the wait: %s (err=%v); want %s sent", got.body, err, uuid)
	}
}

type socketSaw struct {
	status     int
	protoMajor int
	header     http.Header
	body       []byte
	err        error
}

// socketAnswer sends r on c and reads the whole answer.
func socketAnswer(c *http.Client, r *http.Request) <-chan socketSaw {
	ch := make(chan socketSaw, 1)
	go func() {
		resp, err := c.Do(r)
		if err != nil {
			ch <- socketSaw{err: err}
			return
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		ch <- socketSaw{status: resp.StatusCode, protoMajor: resp.ProtoMajor, header: resp.Header, body: body, err: err}
	}()
	return ch
}

// deadlineLog records the write deadlines a handler sets on its response, and
// the one in force when its answer began. net/http's own, from the listener's
// WriteTimeout, is not among them.
type deadlineLog struct {
	mu      sync.Mutex
	last    time.Time
	began   bool
	atBegin time.Time
}

func (l *deadlineLog) whenAnswerBegan() (time.Time, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.atBegin, l.began
}

// deadlineWriter is the response as the handler chain is given it: each write
// deadline set on it is recorded, and passed on.
type deadlineWriter struct {
	http.ResponseWriter
	log *deadlineLog
}

func (d *deadlineWriter) SetWriteDeadline(deadline time.Time) error {
	d.log.mu.Lock()
	d.log.last = deadline
	d.log.mu.Unlock()
	return http.NewResponseController(d.ResponseWriter).SetWriteDeadline(deadline)
}

func (d *deadlineWriter) begin() {
	d.log.mu.Lock()
	defer d.log.mu.Unlock()
	if !d.log.began {
		d.log.began, d.log.atBegin = true, d.log.last
	}
}

func (d *deadlineWriter) WriteHeader(code int) {
	d.begin()
	d.ResponseWriter.WriteHeader(code)
}

func (d *deadlineWriter) Write(p []byte) (int, error) {
	d.begin()
	return d.ResponseWriter.Write(p)
}

func (d *deadlineWriter) Unwrap() http.ResponseWriter { return d.ResponseWriter }
