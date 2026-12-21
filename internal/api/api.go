// Package api is Eranos's JSON API over HTTP, and the server that also
// serves the web app.
//
// A group is reached by its ID, which is the secret in its link: anyone
// with the link can see the group and add to it, so it can be shared in a
// household's chat with no accounts to make. Amounts are strings ("12.50").
// Requests that add something accept an Idempotency-Key header, so a
// double tap or a retry saves once. Changing or deleting an expense needs
// an If-Match header with the version it was read at, so that a change
// someone else made meanwhile isn't overwritten unseen. A browser can keep
// a WebSocket open to hear when its group changes.
package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"github.com/Silentt9879/eranos/internal/ledger"
	"github.com/Silentt9879/eranos/internal/live"
	"github.com/Silentt9879/eranos/internal/money"
	"github.com/Silentt9879/eranos/internal/store"
	"github.com/Silentt9879/eranos/internal/web"
)

// Malaysia's time, for "today" when a request gives no date. A fixed zone,
// as Malaysia has no daylight saving and Windows may lack the tz database.
var myt = time.FixedZone("MYT", 8*60*60)

type server struct {
	store     store.Store
	hub       *live.Hub
	log       *slog.Logger
	metrics   *Metrics
	now       func() time.Time
	reminders bool
	origins   []string

	keyMu sync.Mutex
	key   string // the public key for push services, once read
}

// Options are what the server serves besides the API.
type Options struct {
	// App holds the web app's built files, to serve it too. Nil serves the
	// API alone.
	App fs.FS
	// Reminders says that a worker (cmd/eranos-worker) sends reminders, from
	// the same database: the app offers them only then.
	Reminders bool
	// Metrics count the requests. Nil counts nothing.
	Metrics *Metrics
	// Origins are the app's other addresses, as web.ParseOrigins gives
	// them: a domain of its own, say, in front of its host's. Pages from
	// them may watch a group live, as pages from the server's own may.
	Origins []string
}

// New returns the server's handler. Each change saved to a group is passed
// on through hub, to the browsers watching it.
func New(s store.Store, hub *live.Hub, log *slog.Logger, opt Options) (http.Handler, error) {
	srv := &server{
		store: live.Publishing(s, hub, log), hub: hub, log: log, metrics: opt.Metrics,
		now: time.Now, reminders: opt.Reminders, origins: opt.Origins,
	}
	mux := http.NewServeMux()
	if opt.App != nil {
		if err := web.Register(mux, opt.App, opt.Origins); err != nil {
			return nil, err
		}
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
	mux.Handle("POST /api/groups", srv.handle(srv.createGroup))
	mux.Handle("GET /api/groups/{group}", srv.handle(srv.getGroup))
	mux.Handle("POST /api/groups/{group}/members", srv.handle(srv.addMember))
	mux.Handle("GET /api/groups/{group}/expenses", srv.handle(srv.listExpenses))
	mux.Handle("POST /api/groups/{group}/expenses", srv.handle(srv.addExpense))
	mux.Handle("PUT /api/groups/{group}/expenses/{expense}", srv.handle(srv.updateExpense))
	mux.Handle("DELETE /api/groups/{group}/expenses/{expense}", srv.handle(srv.deleteExpense))
	mux.Handle("GET /api/groups/{group}/payments", srv.handle(srv.listPayments))
	mux.Handle("POST /api/groups/{group}/payments", srv.handle(srv.addPayment))
	mux.Handle("DELETE /api/groups/{group}/payments/{payment}", srv.handle(srv.deletePayment))
	mux.Handle("GET /api/groups/{group}/balances", srv.handle(srv.balances))
	mux.HandleFunc("GET /api/groups/{group}/live", srv.watch)
	mux.Handle("GET /api/push/key", srv.handle(srv.pushKey))
	mux.Handle("PUT /api/groups/{group}/members/{member}/reminders", srv.handle(srv.subscribe))
	mux.Handle("DELETE /api/groups/{group}/members/{member}/reminders", srv.handle(srv.unsubscribe))
	return srv.logRequests(mux), nil
}

// A handlerFunc answers with a status and a body to send as JSON, or an
// error, which handle turns into a status and a message. A 204 has no body.
type handlerFunc func(w http.ResponseWriter, r *http.Request) (int, any, error)

func (s *server) handle(h handlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status, body, err := h(w, r)
		s.answer(w, r, status, body, err)
	})
}

// answer sends body as JSON with status, or, if err isn't nil, the status
// and message err calls for.
func (s *server) answer(w http.ResponseWriter, r *http.Request, status int, body any, err error) {
	if err != nil {
		status = statusOf(err)
		msg := err.Error()
		if status == http.StatusInternalServerError {
			s.log.Error("request failed", "route", r.Pattern, "err", err)
			msg = "something went wrong on our side"
		}
		body = map[string]string{"error": msg}
	}
	if status == http.StatusNoContent {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}

// errNoIfMatch is a change to an expense sent without the version it was
// made to.
var errNoIfMatch = errors.New(`changing an expense needs an If-Match header with the version you read, such as "3"`)

// badRequest marks an error as the client's to fix.
type badRequest struct{ error }

func (e badRequest) Unwrap() error { return e.error }

func invalid(format string, args ...any) error {
	return badRequest{fmt.Errorf(format, args...)}
}

func statusOf(err error) int {
	var bad badRequest
	switch {
	case errors.Is(err, store.ErrNotFound), errors.Is(err, errNoReminders):
		return http.StatusNotFound
	case errors.Is(err, store.ErrNameTaken):
		return http.StatusConflict
	// As the IETF's Idempotency-Key draft says for a key reused with a
	// different request.
	case errors.Is(err, store.ErrKeyReused):
		return http.StatusUnprocessableEntity
	case errors.Is(err, store.ErrConflict):
		return http.StatusPreconditionFailed
	case errors.Is(err, errNoIfMatch):
		return http.StatusPreconditionRequired
	case errors.Is(err, live.ErrTooManyWatchers), errors.Is(err, live.ErrStopping):
		return http.StatusServiceUnavailable
	case errors.As(err, &bad),
		errors.Is(err, store.ErrNotMember),
		errors.Is(err, store.ErrGroupFull),
		errors.Is(err, money.ErrFormat),
		errors.Is(err, ledger.ErrAmount),
		errors.Is(err, ledger.ErrNoMembers),
		errors.Is(err, ledger.ErrDuplicate),
		errors.Is(err, ledger.ErrUnits),
		errors.Is(err, ledger.ErrNegative),
		errors.Is(err, ledger.ErrSum):
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

// decode reads a JSON body of at most 64 KB into v, refusing fields it
// doesn't know (a typo shouldn't be silently ignored), and returns the raw
// body for the idempotency fingerprint.
func decode(w http.ResponseWriter, r *http.Request, v any) ([]byte, error) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		return nil, invalid("the request body is too large")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, money.ErrFormat) {
			return nil, err
		}
		return nil, invalid("the request body isn't valid: %v", err)
	}
	return body, nil
}

// idempotency reads the Idempotency-Key header and fingerprints the request.
func idempotency(r *http.Request, body []byte) (store.Idempotency, error) {
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		return store.Idempotency{}, nil
	}
	if len(key) > 255 {
		return store.Idempotency{}, invalid("the Idempotency-Key is too long (255 characters at most)")
	}
	sum := sha256.Sum256(append([]byte(r.Method+" "+r.URL.Path+"\n"), body...))
	return store.Idempotency{Key: key, Fingerprint: hex.EncodeToString(sum[:])}, nil
}

// name trims a name and checks its length.
func name(what, s string, most int) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", invalid("%s can't be empty", what)
	}
	if utf8.RuneCountInString(s) > most {
		return "", invalid("%s can be %d characters at most", what, most)
	}
	return s, nil
}

// date checks a YYYY-MM-DD date, or gives today's in Malaysia.
func (s *server) date(what, d string) (string, error) {
	if d == "" {
		return s.now().In(myt).Format(time.DateOnly), nil
	}
	if _, err := time.Parse(time.DateOnly, d); err != nil {
		return "", invalid("%s must be a date like 2026-12-31", what)
	}
	return d, nil
}

func (s *server) createGroup(w http.ResponseWriter, r *http.Request) (int, any, error) {
	var req struct {
		Name    string   `json:"name"`
		Members []string `json:"members"`
	}
	if _, err := decode(w, r, &req); err != nil {
		return 0, nil, err
	}
	groupName, err := name("the group's name", req.Name, 60)
	if err != nil {
		return 0, nil, err
	}
	members := make([]string, len(req.Members))
	for i, m := range req.Members {
		if members[i], err = name("a person's name", m, 40); err != nil {
			return 0, nil, err
		}
	}
	g, err := s.store.CreateGroup(r.Context(), groupName, members)
	return http.StatusCreated, g, err
}

func (s *server) getGroup(_ http.ResponseWriter, r *http.Request) (int, any, error) {
	g, err := s.store.Group(r.Context(), r.PathValue("group"))
	return http.StatusOK, g, err
}

func (s *server) addMember(w http.ResponseWriter, r *http.Request) (int, any, error) {
	var req struct {
		Name string `json:"name"`
	}
	if _, err := decode(w, r, &req); err != nil {
		return 0, nil, err
	}
	n, err := name("a person's name", req.Name, 40)
	if err != nil {
		return 0, nil, err
	}
	m, err := s.store.AddMember(r.Context(), r.PathValue("group"), n)
	return http.StatusCreated, m, err
}

func (s *server) listExpenses(_ http.ResponseWriter, r *http.Request) (int, any, error) {
	e, err := s.store.Expenses(r.Context(), r.PathValue("group"))
	return http.StatusOK, e, err
}

// expenseRequest is an expense to add, or what to change one to. Without a
// split it is shared equally by everyone in the group.
type expenseRequest struct {
	Description string    `json:"description"`
	Amount      money.Sen `json:"amount"`
	PaidBy      string    `json:"paidBy"`
	SpentOn     string    `json:"spentOn"`
	Split       *struct {
		// "equal" between Members (everyone when empty), "shares" by
		// Shares' units, or "exact" with Amounts given.
		Type    string          `json:"type"`
		Members []string        `json:"members"`
		Shares  []ledger.Weight `json:"shares"`
		Amounts []ledger.Share  `json:"amounts"`
	} `json:"split"`
}

func (s *server) addExpense(w http.ResponseWriter, r *http.Request) (int, any, error) {
	var req expenseRequest
	body, err := decode(w, r, &req)
	if err != nil {
		return 0, nil, err
	}
	idem, err := idempotency(r, body)
	if err != nil {
		return 0, nil, err
	}
	e, err := s.expense(r, req)
	if err != nil {
		return 0, nil, err
	}
	saved, replayed, err := s.store.AddExpense(r.Context(), r.PathValue("group"), e, idem)
	return created(replayed), saved, err
}

// updateExpense changes an expense to what the request says, as for adding
// one. Sent again after it went through, it finds the expense already as
// it asks, and answers as the first time rather than with a conflict.
func (s *server) updateExpense(w http.ResponseWriter, r *http.Request) (int, any, error) {
	version, err := ifMatch(r)
	if err != nil {
		return 0, nil, err
	}
	var req expenseRequest
	if _, err := decode(w, r, &req); err != nil {
		return 0, nil, err
	}
	e, err := s.expense(r, req)
	if err != nil {
		return 0, nil, err
	}
	ctx, groupID, id := r.Context(), r.PathValue("group"), r.PathValue("expense")
	saved, err := s.store.UpdateExpense(ctx, groupID, id, version, e)
	if errors.Is(err, store.ErrConflict) {
		if now, ok := s.findExpense(r, id); ok && sameContent(now, e) {
			saved, err = now, nil
		}
	}
	if err != nil {
		return 0, nil, err
	}
	w.Header().Set("ETag", etag(saved.Version))
	return http.StatusOK, saved, nil
}

func (s *server) deleteExpense(_ http.ResponseWriter, r *http.Request) (int, any, error) {
	version, err := ifMatch(r)
	if err != nil {
		return 0, nil, err
	}
	err = s.store.DeleteExpense(r.Context(), r.PathValue("group"), r.PathValue("expense"), version)
	return http.StatusNoContent, nil, err
}

// findExpense looks for an expense in the request's group.
func (s *server) findExpense(r *http.Request, id string) (store.Expense, bool) {
	expenses, err := s.store.Expenses(r.Context(), r.PathValue("group"))
	if err != nil {
		return store.Expense{}, false
	}
	i := slices.IndexFunc(expenses, func(e store.Expense) bool { return e.ID == id })
	if i < 0 {
		return store.Expense{}, false
	}
	return expenses[i], true
}

// sameContent reports whether two expenses say the same thing, whatever
// their IDs and versions.
func sameContent(a, b store.Expense) bool {
	return a.Description == b.Description && a.Amount == b.Amount && a.PaidBy == b.PaidBy &&
		a.SpentOn == b.SpentOn && slices.Equal(a.Shares, b.Shares)
}

// ifMatch reads the version from an If-Match header. It holds the ETag of
// the expense as it was read, which is its version in quotes, such as "3".
func ifMatch(r *http.Request) (int64, error) {
	h := r.Header.Get("If-Match")
	if h == "" {
		return 0, errNoIfMatch
	}
	digits, quoted := strings.CutPrefix(h, `"`)
	digits, closed := strings.CutSuffix(digits, `"`)
	version, err := strconv.ParseInt(digits, 10, 64)
	if !quoted || !closed || err != nil || version < 1 {
		return 0, invalid(`If-Match must be the version you read in quotes, such as "3"`)
	}
	return version, nil
}

// etag is the ETag of an expense at a version.
func etag(version int64) string { return `"` + strconv.FormatInt(version, 10) + `"` }

// expense turns a request to add or change an expense into the expense,
// checking it and splitting its amount.
func (s *server) expense(r *http.Request, req expenseRequest) (store.Expense, error) {
	g, err := s.store.Group(r.Context(), r.PathValue("group"))
	if err != nil {
		return store.Expense{}, err
	}
	desc, err := name("the description", req.Description, 200)
	if err != nil {
		return store.Expense{}, err
	}
	spentOn, err := s.date("spentOn", req.SpentOn)
	if err != nil {
		return store.Expense{}, err
	}

	var shares []ledger.Share
	split := req.Split
	switch {
	case split == nil || split.Type == "equal":
		members := []string(nil)
		if split != nil {
			members = split.Members
		}
		if len(members) == 0 {
			for _, m := range g.Members {
				members = append(members, m.ID)
			}
		}
		shares, err = ledger.SplitEqual(req.Amount, members)
	case split.Type == "shares":
		shares, err = ledger.SplitByShares(req.Amount, split.Shares)
	case split.Type == "exact":
		shares, err = ledger.SplitExact(req.Amount, split.Amounts)
	default:
		err = invalid(`split.type must be "equal", "shares" or "exact"`)
	}
	if err != nil {
		return store.Expense{}, err
	}
	return store.Expense{
		Description: desc,
		Amount:      req.Amount,
		PaidBy:      req.PaidBy,
		SpentOn:     spentOn,
		Shares:      shares,
	}, nil
}

func (s *server) listPayments(_ http.ResponseWriter, r *http.Request) (int, any, error) {
	p, err := s.store.Payments(r.Context(), r.PathValue("group"))
	return http.StatusOK, p, err
}

func (s *server) addPayment(w http.ResponseWriter, r *http.Request) (int, any, error) {
	var req struct {
		From   string    `json:"from"`
		To     string    `json:"to"`
		Amount money.Sen `json:"amount"`
		PaidOn string    `json:"paidOn"`
	}
	body, err := decode(w, r, &req)
	if err != nil {
		return 0, nil, err
	}
	idem, err := idempotency(r, body)
	if err != nil {
		return 0, nil, err
	}
	if req.Amount <= 0 {
		return 0, nil, ledger.ErrAmount
	}
	if req.From == req.To {
		return 0, nil, invalid("a payment needs two different people")
	}
	paidOn, err := s.date("paidOn", req.PaidOn)
	if err != nil {
		return 0, nil, err
	}
	p, replayed, err := s.store.AddPayment(r.Context(), r.PathValue("group"), store.Payment{
		From: req.From, To: req.To, Amount: req.Amount, PaidOn: paidOn,
	}, idem)
	return created(replayed), p, err
}

func (s *server) deletePayment(_ http.ResponseWriter, r *http.Request) (int, any, error) {
	err := s.store.DeletePayment(r.Context(), r.PathValue("group"), r.PathValue("payment"))
	return http.StatusNoContent, nil, err
}

// created is 201 for something new, and 200 when a retried request gets
// back what the first one saved.
func created(replayed bool) int {
	if replayed {
		return http.StatusOK
	}
	return http.StatusCreated
}

// balances answers with everyone's balance and the payments that would
// settle the group.
func (s *server) balances(_ http.ResponseWriter, r *http.Request) (int, any, error) {
	ctx, id := r.Context(), r.PathValue("group")
	g, err := s.store.Group(ctx, id)
	if err != nil {
		return 0, nil, err
	}
	expenses, err := s.store.Expenses(ctx, id)
	if err != nil {
		return 0, nil, err
	}
	payments, err := s.store.Payments(ctx, id)
	if err != nil {
		return 0, nil, err
	}

	members := make([]string, len(g.Members))
	for i, m := range g.Members {
		members[i] = m.ID
	}
	le := make([]ledger.Expense, len(expenses))
	for i, e := range expenses {
		le[i] = ledger.Expense{PaidBy: e.PaidBy, Amount: e.Amount, Shares: e.Shares}
	}
	lp := make([]ledger.Payment, len(payments))
	for i, p := range payments {
		lp[i] = ledger.Payment{From: p.From, To: p.To, Amount: p.Amount}
	}
	bal := ledger.Balances(members, le, lp)
	settle := ledger.SettleUp(bal)
	if settle == nil {
		settle = []ledger.Transfer{}
	}
	return http.StatusOK, map[string]any{"balances": bal, "settleUp": settle}, nil
}

// pingEvery is how often a watching browser is pinged. A connection that
// carries nothing for long may be dropped on the way, by a phone network
// or a proxy, and a browser that has gone without closing its connection
// is found when it doesn't answer.
var pingEvery = 30 * time.Second

// answerWithin is how long a watching browser has to take a message, or
// answer a ping, before it's taken to be gone.
var answerWithin = 10 * time.Second

// changed is the message a watching browser gets when its group changes.
var changed = []byte(`{"type":"changed"}`)

// watch keeps a WebSocket open to a browser, and tells it each time the
// group changes. It sends nothing else: the browser reads the group again.
func (s *server) watch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("group")
	if _, err := s.store.Group(r.Context(), id); err != nil {
		s.answer(w, r, 0, nil, err)
		return
	}
	// Watch before the connection is open, so that no change made once the
	// browser hears it's open is missed.
	watcher, err := s.hub.Watch(id)
	if err != nil {
		s.answer(w, r, 0, nil, err)
		return
	}
	defer watcher.Stop()

	// The server's read and write timeouts are for requests, and would cut
	// off a connection that stays open. net/http's documentation leaves
	// clearing them to whoever takes over the connection. (Go 1.27 clears
	// them itself, but doesn't promise to.)
	rc := http.NewResponseController(w)
	if err := errors.Join(rc.SetReadDeadline(time.Time{}), rc.SetWriteDeadline(time.Time{})); err != nil {
		s.answer(w, r, 0, nil, fmt.Errorf("keeping the connection open: %w", err))
		return
	}
	// Accept refuses a request from a page on another site, which a
	// browser shows in the Origin header: one that's neither this server's
	// own host nor one of its other origins.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: s.origins})
	if err != nil {
		return // Accept has answered
	}
	defer conn.CloseNow()
	// The browser sends nothing, but reading is how its pongs, and its
	// closing the connection, are heard. ctx ends when the connection does.
	ctx := conn.CloseRead(r.Context())

	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	for {
		select {
		case _, open := <-watcher.Changes:
			if !open {
				// The browser reconnects, to another server if there is one.
				conn.Close(websocket.StatusGoingAway, "the server is stopping")
				return
			}
			if err := within(ctx, answerWithin, func(ctx context.Context) error {
				return conn.Write(ctx, websocket.MessageText, changed)
			}); err != nil {
				return
			}
		case <-ping.C:
			if err := within(ctx, answerWithin, conn.Ping); err != nil {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

// within runs f with a context that ends after d.
func within(ctx context.Context, d time.Duration, f func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	return f(ctx)
}

// logRequests logs and counts each request by its route pattern, never its
// path: a path holds a group's ID, which is the secret in its link.
func (s *server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		took := time.Since(start)
		route := r.Pattern
		if route == "" {
			route = "(no route)"
		}
		s.metrics.request(route, rec.status, took)
		s.log.Info("request", "route", route, "status", rec.status, "took", took.Round(time.Microsecond))
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// Unwrap gives the ResponseWriter underneath, so that a WebSocket can take
// over the connection, and http.ResponseController can reach it.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
