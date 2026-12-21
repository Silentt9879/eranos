package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Silentt9879/eranos/internal/live"
	"github.com/Silentt9879/eranos/internal/store"
)

type client struct {
	t *testing.T
	h http.Handler
}

func newClient(t *testing.T) *client {
	h, err := New(store.NewMemory(), live.NewHub(nil, nil), slog.New(slog.NewTextHandler(io.Discard, nil)), Options{})
	if err != nil {
		t.Fatal(err)
	}
	return &client{t, h}
}

// do sends a request and decodes the JSON answer into out, if given.
func (c *client) do(method, path, body string, headers map[string]string, out any) int {
	c.t.Helper()
	rec := c.send(method, path, body, headers)
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			c.t.Fatalf("%s %s: %v in %s", method, path, err, rec.Body)
		}
	}
	return rec.Code
}

// send sends a request and gives back the whole answer.
func (c *client) send(method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	return rec
}

type errorBody struct {
	Error string `json:"error"`
}

// A house of three: an electricity bill split equally, rent by room size,
// then Ali pays Jay back.
func TestHouseholdFlow(t *testing.T) {
	c := newClient(t)
	var g store.Group
	if code := c.do("POST", "/api/groups", `{"name":"Sri Petaling house","members":["Jay","Ali","Mei"]}`, nil, &g); code != 201 {
		t.Fatalf("create group: %d", code)
	}
	jay, ali, mei := g.Members[0].ID, g.Members[1].ID, g.Members[2].ID
	base := "/api/groups/" + g.ID

	// RM182.40 between three: 60.80 each.
	var e store.Expense
	code := c.do("POST", base+"/expenses", `{"description":"Electricity, November","amount":"182.40","paidBy":"`+jay+`","spentOn":"2026-12-01"}`, nil, &e)
	if code != 201 || len(e.Shares) != 3 || e.Shares[0].Amount != 6080 {
		t.Fatalf("electricity: %d %+v", code, e)
	}

	// Rent of RM2,100, Jay's big room 2 units: 1050, 525, 525. Mei paid it.
	rent := `{"description":"Rent, December","amount":"2100","paidBy":"` + mei + `","split":{"type":"shares","shares":[` +
		`{"member":"` + jay + `","units":2},{"member":"` + ali + `","units":1},{"member":"` + mei + `","units":1}]}}`
	if code := c.do("POST", base+"/expenses", rent, nil, &e); code != 201 || e.Shares[0].Amount != 105000 {
		t.Fatalf("rent: %d %+v", code, e)
	}

	var bal struct {
		Balances []struct {
			Member string `json:"member"`
			Amount string `json:"amount"`
		} `json:"balances"`
		SettleUp []struct {
			From, To, Amount string
		} `json:"settleUp"`
	}
	c.do("GET", base+"/balances", "", nil, &bal)
	// Jay: paid 182.40, owes 60.80 + 1050 = -928.40. Ali: -60.80 - 525 =
	// -585.80. Mei: paid 2100, owes 60.80 + 525 = +1514.20.
	want := map[string]string{jay: "-928.40", ali: "-585.80", mei: "1514.20"}
	for _, b := range bal.Balances {
		if want[b.Member] != b.Amount {
			t.Errorf("balance of %s: %s, want %s", b.Member, b.Amount, want[b.Member])
		}
	}
	if len(bal.SettleUp) != 2 {
		t.Fatalf("settle up: %+v", bal.SettleUp)
	}

	// Ali pays Mei back in full.
	var p store.Payment
	if code := c.do("POST", base+"/payments", `{"from":"`+ali+`","to":"`+mei+`","amount":"585.80"}`, nil, &p); code != 201 {
		t.Fatalf("payment: %d", code)
	}
	c.do("GET", base+"/balances", "", nil, &bal)
	if bal.Balances[1].Amount != "0.00" || len(bal.SettleUp) != 1 || bal.SettleUp[0].From != jay || bal.SettleUp[0].Amount != "928.40" {
		t.Fatalf("after Ali pays: %+v", bal)
	}
}

func TestRetriedExpenseIsSavedOnce(t *testing.T) {
	c := newClient(t)
	var g store.Group
	c.do("POST", "/api/groups", `{"name":"Trip","members":["Jay","Mei"]}`, nil, &g)
	base := "/api/groups/" + g.ID
	body := `{"description":"Petrol","amount":"80","paidBy":"` + g.Members[0].ID + `"}`
	key := map[string]string{"Idempotency-Key": "8a1f-petrol"}

	var first, second store.Expense
	if code := c.do("POST", base+"/expenses", body, key, &first); code != 201 {
		t.Fatalf("first: %d", code)
	}
	if code := c.do("POST", base+"/expenses", body, key, &second); code != 200 || second.ID != first.ID {
		t.Fatalf("retry: %d, id %s, want 200 and %s", code, second.ID, first.ID)
	}
	var all []store.Expense
	c.do("GET", base+"/expenses", "", nil, &all)
	if len(all) != 1 {
		t.Fatalf("%d expenses saved, want 1", len(all))
	}

	var e errorBody
	other := strings.Replace(body, `"80"`, `"90"`, 1)
	if code := c.do("POST", base+"/expenses", other, key, &e); code != 422 {
		t.Fatalf("same key, different amount: %d %s", code, e.Error)
	}
}

func TestBadRequests(t *testing.T) {
	c := newClient(t)
	var g store.Group
	c.do("POST", "/api/groups", `{"name":"House","members":["Jay","Ali"]}`, nil, &g)
	base := "/api/groups/" + g.ID
	jay, ali := g.Members[0].ID, g.Members[1].ID

	tests := []struct {
		name, method, path, body string
		code                     int
		msg                      string
	}{
		{"unknown group", "GET", "/api/groups/NOPE/balances", "", 404, "not found"},
		{"group without a name", "POST", "/api/groups", `{"name":"  "}`, 400, "the group's name can't be empty"},
		{"same name twice", "POST", base + "/members", `{"name":"jay"}`, 409, "someone in the group already has that name"},
		{"amount as a number", "POST", base + "/expenses", `{"description":"x","amount":12.5,"paidBy":"` + jay + `"}`, 400, "an amount must be a number like 12, 12.5 or 12.50"},
		{"fraction of a sen", "POST", base + "/expenses", `{"description":"x","amount":"1.005","paidBy":"` + jay + `"}`, 400, "an amount must be a number like 12, 12.5 or 12.50"},
		{"zero amount", "POST", base + "/expenses", `{"description":"x","amount":"0","paidBy":"` + jay + `"}`, 400, "the amount must be more than zero"},
		{"payer not in the group", "POST", base + "/expenses", `{"description":"x","amount":"5","paidBy":"stranger"}`, 400, "that person isn't in the group"},
		{"exact split that doesn't add up", "POST", base + "/expenses", `{"description":"x","amount":"50","paidBy":"` + jay + `","split":{"type":"exact","amounts":[{"member":"` + jay + `","amount":"20"},{"member":"` + ali + `","amount":"20"}]}}`, 400, "the parts don't add up to the total: they add up to 40.00, not 50.00"},
		{"unknown split", "POST", base + "/expenses", `{"description":"x","amount":"5","paidBy":"` + jay + `","split":{"type":"half"}}`, 400, `split.type must be "equal", "shares" or "exact"`},
		{"misspelt field", "POST", base + "/expenses", `{"descripton":"x","amount":"5","paidBy":"` + jay + `"}`, 400, `the request body isn't valid: json: unknown field "descripton"`},
		{"bad date", "POST", base + "/expenses", `{"description":"x","amount":"5","paidBy":"` + jay + `","spentOn":"1/12/2026"}`, 400, "spentOn must be a date like 2026-12-31"},
		{"paying yourself", "POST", base + "/payments", `{"from":"` + jay + `","to":"` + jay + `","amount":"5"}`, 400, "a payment needs two different people"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var e errorBody
			code := c.do(tt.method, tt.path, tt.body, nil, &e)
			if code != tt.code || e.Error != tt.msg {
				t.Fatalf("got %d %q, want %d %q", code, e.Error, tt.code, tt.msg)
			}
		})
	}
}

// Fixing a mistake: Jay changes an expense, the change is safe to send
// twice, a change made to the old version is refused, and deleting takes
// it out of everyone's balance.
func TestChangingAndDeleting(t *testing.T) {
	c := newClient(t)
	var g store.Group
	c.do("POST", "/api/groups", `{"name":"House","members":["Jay","Ali"]}`, nil, &g)
	jay, ali := g.Members[0].ID, g.Members[1].ID
	base := "/api/groups/" + g.ID
	balanceOfAli := func() string {
		t.Helper()
		var bal struct {
			Balances []struct{ Member, Amount string } `json:"balances"`
		}
		c.do("GET", base+"/balances", "", nil, &bal)
		return bal.Balances[1].Amount
	}

	var e store.Expense
	if code := c.do("POST", base+"/expenses", `{"description":"Petrol","amount":"100","paidBy":"`+jay+`"}`, nil, &e); code != 201 || e.Version != 1 {
		t.Fatalf("adding: %d, version %d", code, e.Version)
	}
	path := base + "/expenses/" + e.ID

	// It was RM120, not RM100.
	change := `{"description":"Petrol","amount":"120","paidBy":"` + jay + `","spentOn":"` + e.SpentOn + `"}`
	rec := c.send("PUT", path, change, map[string]string{"If-Match": `"1"`})
	var changed store.Expense
	json.Unmarshal(rec.Body.Bytes(), &changed)
	if rec.Code != 200 || changed.Version != 2 || changed.Amount != 12000 || changed.ID != e.ID || rec.Header().Get("ETag") != `"2"` {
		t.Fatalf("changing: %d %s, ETag %s", rec.Code, rec.Body, rec.Header().Get("ETag"))
	}
	if got := balanceOfAli(); got != "-60.00" {
		t.Errorf("Ali's balance after the change: %s, want -60.00", got)
	}

	// The same change again, as when the answer was lost: already done.
	rec = c.send("PUT", path, change, map[string]string{"If-Match": `"1"`})
	if rec.Code != 200 || rec.Header().Get("ETag") != `"2"` {
		t.Errorf("the same change again: %d %s, ETag %s; want 200 and version 2", rec.Code, rec.Body, rec.Header().Get("ETag"))
	}
	// A different change made to version 1 would undo Jay's unseen.
	var problem errorBody
	other := strings.Replace(change, `"120"`, `"90"`, 1)
	if code := c.do("PUT", path, other, map[string]string{"If-Match": `"1"`}, &problem); code != 412 || problem.Error != "the expense has changed since you read it" {
		t.Errorf("a change to version 1 of 2: %d %q, want 412", code, problem.Error)
	}

	// Deleting needs the version too.
	if code := c.do("DELETE", path, "", nil, &problem); code != 428 {
		t.Errorf("deleting without If-Match: %d %q, want 428", code, problem.Error)
	}
	if code := c.do("DELETE", path, "", map[string]string{"If-Match": `"1"`}, &problem); code != 412 {
		t.Errorf("deleting version 1 of 2: %d %q, want 412", code, problem.Error)
	}
	rec = c.send("DELETE", path, "", map[string]string{"If-Match": `"2"`})
	if rec.Code != 204 || rec.Body.Len() != 0 || rec.Header().Get("Content-Type") != "" {
		t.Fatalf("deleting: %d %q, Content-Type %q; want 204 and nothing", rec.Code, rec.Body, rec.Header().Get("Content-Type"))
	}
	if code := c.do("DELETE", path, "", map[string]string{"If-Match": `"2"`}, &problem); code != 404 {
		t.Errorf("deleting again: %d, want 404", code)
	}
	if got := balanceOfAli(); got != "0.00" {
		t.Errorf("Ali's balance after the delete: %s, want 0.00", got)
	}

	// A payment can be deleted, and needs no version: payments never change.
	var p store.Payment
	c.do("POST", base+"/payments", `{"from":"`+ali+`","to":"`+jay+`","amount":"60"}`, nil, &p)
	if rec := c.send("DELETE", base+"/payments/"+p.ID, "", nil); rec.Code != 204 || rec.Body.Len() != 0 {
		t.Fatalf("deleting a payment: %d %q", rec.Code, rec.Body)
	}
	if code := c.do("DELETE", base+"/payments/"+p.ID, "", nil, &problem); code != 404 {
		t.Errorf("deleting a payment again: %d, want 404", code)
	}
	var payments []store.Payment
	if c.do("GET", base+"/payments", "", nil, &payments); len(payments) != 0 {
		t.Errorf("payments after the delete: %+v", payments)
	}
}

// A change is checked like a new expense, and only reaches expenses of the
// group in its link.
func TestBadChanges(t *testing.T) {
	c := newClient(t)
	var g, other store.Group
	c.do("POST", "/api/groups", `{"name":"House","members":["Jay","Ali"]}`, nil, &g)
	c.do("POST", "/api/groups", `{"name":"Trip","members":["Mei"]}`, nil, &other)
	jay := g.Members[0].ID
	var e store.Expense
	c.do("POST", "/api/groups/"+g.ID+"/expenses", `{"description":"Petrol","amount":"100","paidBy":"`+jay+`"}`, nil, &e)
	path := "/api/groups/" + g.ID + "/expenses/" + e.ID
	body := `{"description":"Petrol","amount":"120","paidBy":"` + jay + `"}`

	tests := []struct {
		name, method, path, ifMatch, body string
		code                              int
		msg                               string
	}{
		{"no If-Match", "PUT", path, "", body, 428, `changing an expense needs an If-Match header with the version you read, such as "3"`},
		{"no If-Match, and a bad body", "PUT", path, "", `{`, 428, `changing an expense needs an If-Match header with the version you read, such as "3"`},
		{"unquoted version", "PUT", path, `1`, body, 400, `If-Match must be the version you read in quotes, such as "3"`},
		{"weak ETag", "PUT", path, `W/"1"`, body, 400, `If-Match must be the version you read in quotes, such as "3"`},
		{"any version", "DELETE", path, `*`, "", 400, `If-Match must be the version you read in quotes, such as "3"`},
		{"version 0", "PUT", path, `"0"`, body, 400, `If-Match must be the version you read in quotes, such as "3"`},
		{"changed to nothing", "PUT", path, `"1"`, `{"description":"Petrol","amount":"0","paidBy":"` + jay + `"}`, 400, "the amount must be more than zero"},
		{"paid by someone from another group", "PUT", path, `"1"`, `{"description":"Petrol","amount":"5","paidBy":"` + other.Members[0].ID + `"}`, 400, "that person isn't in the group"},
		{"unknown expense", "PUT", "/api/groups/" + g.ID + "/expenses/NOPE", `"1"`, body, 404, "not found"},
		{"through another group's link", "PUT", "/api/groups/" + other.ID + "/expenses/" + e.ID, `"1"`, `{"description":"Petrol","amount":"5","paidBy":"` + other.Members[0].ID + `"}`, 404, "not found"},
		{"deleted through another group's link", "DELETE", "/api/groups/" + other.ID + "/expenses/" + e.ID, `"1"`, "", 404, "not found"},
		{"unknown payment", "DELETE", "/api/groups/" + g.ID + "/payments/" + e.ID, "", "", 404, "not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			headers := map[string]string{}
			if tt.ifMatch != "" {
				headers["If-Match"] = tt.ifMatch
			}
			var problem errorBody
			if code := c.do(tt.method, tt.path, tt.body, headers, &problem); code != tt.code || problem.Error != tt.msg {
				t.Fatalf("got %d %q, want %d %q", code, problem.Error, tt.code, tt.msg)
			}
		})
	}

	var all []store.Expense
	if c.do("GET", "/api/groups/"+g.ID+"/expenses", "", nil, &all); len(all) != 1 || all[0].Version != 1 || all[0].Amount != 10000 {
		t.Errorf("after the bad changes: %+v, want the expense as it was", all)
	}
}

// With the web app, one server serves its pages beside the API, and logs a
// group's page by its route, never by the path that holds the group's ID.
func TestServesTheWebAppBesideTheAPI(t *testing.T) {
	var logs bytes.Buffer
	app := fstest.MapFS{"index.html": {Data: []byte("<!doctype html><title>Eranos</title>")}}
	opt := Options{App: app, Origins: []string{"https://eranos.example"}}
	h, err := New(store.NewMemory(), live.NewHub(nil, nil), slog.New(slog.NewTextHandler(&logs, nil)), opt)
	if err != nil {
		t.Fatal(err)
	}
	c := &client{t, h}

	var g store.Group
	if code := c.do("POST", "/api/groups", `{"name":"House","members":["Jay"]}`, nil, &g); code != 201 {
		t.Fatalf("create group: %d", code)
	}
	for _, path := range []string{"/", "/g/" + g.ID} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<title>Eranos</title>") {
			t.Errorf("%s: %d %q", path, rec.Code, rec.Body)
		}
		// A page at the app's other origin may watch the group live from there.
		if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, " wss://eranos.example;") {
			t.Errorf("%s: the policy doesn't name the other origin: %q", path, csp)
		}
	}
	var e errorBody
	if code := c.do("GET", "/api/groups/NOPE", "", nil, &e); code != 404 || e.Error != "not found" {
		t.Errorf("an unknown group over the API: %d %q", code, e.Error)
	}
	if !strings.Contains(logs.String(), `route="GET /g/{group}"`) {
		t.Errorf("the group's page isn't logged by its route:\n%s", logs.String())
	}
	if strings.Contains(logs.String(), g.ID) {
		t.Errorf("the log holds the group's ID:\n%s", logs.String())
	}

	// Without the app, there are no pages.
	rec := httptest.NewRecorder()
	newClient(t).h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 404 {
		t.Errorf("/ without the app: %d, want 404", rec.Code)
	}
}
