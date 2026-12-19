package remind

import (
	"testing"
	"time"

	"github.com/Silentt9879/eranos/internal/ledger"
	"github.com/Silentt9879/eranos/internal/money"
	"github.com/Silentt9879/eranos/internal/store"
)

func TestHours(t *testing.T) {
	for s, want := range map[string]Hours{"10-20": {10, 20}, "0-24": {0, 24}, "9-10": {9, 10}} {
		got, err := ParseHours(s)
		if err != nil || got != want || got.String() != s {
			t.Errorf("ParseHours(%q) = %v, %v", s, got, err)
		}
	}
	for _, s := range []string{"", "10", "20-10", "10-10", "-1-20", "10-25", "a-b", "10-20-30", " 10-20"} {
		if _, err := ParseHours(s); err == nil {
			t.Errorf("ParseHours(%q) gave no error", s)
		}
	}

	day := Default.Hours
	for at, open := range map[string]bool{
		"2026-12-21T01:59:59Z": false, // 09:59:59 in Malaysia
		"2026-12-21T02:00:00Z": true,  // 10:00
		"2026-12-21T11:59:59Z": true,  // 19:59:59
		"2026-12-21T12:00:00Z": false, // 20:00
		"2026-12-20T20:00:00Z": false, // 04:00, already the 21st
	} {
		tm, _ := time.Parse(time.RFC3339, at)
		if day.Open(tm) != open {
			t.Errorf("open at %s: %v", at, !open)
		}
	}
	if all := (Hours{0, 24}); !all.Open(time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)) {
		t.Error("0-24 isn't open at midnight in Malaysia")
	}
}

func TestOwedThroughout(t *testing.T) {
	day := func(n int) time.Time { return time.Date(2026, 12, 1+n, 12, 0, 0, 0, time.UTC) }
	since := day(7)
	// Mei pays RM100.00 for dinner, split between her and Ali.
	dinner := func(on int) store.Expense {
		return store.Expense{PaidBy: "mei", Amount: 10000, CreatedAt: day(on), Shares: []ledger.Share{{Member: "mei", Amount: 5000}, {Member: "ali", Amount: 5000}}}
	}
	pays := func(from, to string, amount money.Sen, on int) store.Payment {
		return store.Payment{From: from, To: to, Amount: amount, CreatedAt: day(on)}
	}
	for _, c := range []struct {
		name     string
		expenses []store.Expense
		payments []store.Payment
		least    money.Sen
		who      string
		due      bool
	}{
		{name: "owed all week", expenses: []store.Expense{dinner(0)}, due: true},
		{name: "added exactly a week ago", expenses: []store.Expense{dinner(7)}, due: true},
		{name: "added since", expenses: []store.Expense{dinner(8)}},
		{name: "the one owed", expenses: []store.Expense{dinner(0)}, who: "mei"},
		{name: "someone else's", expenses: []store.Expense{dinner(0)}, who: "jay"},
		{name: "paid since", expenses: []store.Expense{dinner(0)}, payments: []store.Payment{pays("ali", "mei", 5000, 9)}},
		{name: "paid nearly all", expenses: []store.Expense{dinner(0)}, payments: []store.Payment{pays("ali", "mei", 4950, 9)}, least: 100},
		{name: "paid some", expenses: []store.Expense{dinner(0)}, payments: []store.Payment{pays("ali", "mei", 4900, 9)}, least: 100, due: true},
		{name: "less than the least", expenses: []store.Expense{dinner(0)}, least: 5001},
		{name: "just the least", expenses: []store.Expense{dinner(0)}, least: 5000, due: true},
		{
			name:     "settled up, then owed again",
			expenses: []store.Expense{dinner(0), dinner(10)},
			payments: []store.Payment{pays("ali", "mei", 5000, 9)},
		},
		{
			name:     "settled up before the week",
			expenses: []store.Expense{dinner(5), dinner(0)},
			payments: []store.Payment{pays("ali", "mei", 5000, 3)},
			due:      true,
		},
		{
			name:     "owed more, then less, but still owed",
			expenses: []store.Expense{dinner(0), dinner(8)},
			payments: []store.Payment{pays("ali", "mei", 7500, 9)},
			least:    100,
			due:      true,
		},
		{name: "handed money", payments: []store.Payment{pays("mei", "ali", 3000, 1)}, due: true},
		{name: "paid back", payments: []store.Payment{pays("mei", "ali", 3000, 1), pays("ali", "mei", 3000, 10)}},
	} {
		who := c.who
		if who == "" {
			who = "ali"
		}
		if got := owedThroughout(who, c.expenses, c.payments, since, max(c.least, 1)); got != c.due {
			t.Errorf("%s: due %v", c.name, got)
		}
	}
}

func TestRM(t *testing.T) {
	for a, want := range map[money.Sen]string{
		0:          "RM0.00",
		5:          "RM0.05",
		5000:       "RM50.00",
		99999:      "RM999.99",
		100000:     "RM1,000.00",
		105000:     "RM1,050.00",
		123456789:  "RM1,234,567.89",
		12345678:   "RM123,456.78",
		-105000:    "-RM1,050.00",
		1000000000: "RM10,000,000.00",
	} {
		if got := rm(a); got != want {
			t.Errorf("rm(%d) = %q, want %q", a, got, want)
		}
	}
}

func TestNotification(t *testing.T) {
	g := store.Group{ID: "g1", Name: "Sri Petaling house", Members: []store.Member{
		{ID: "ali", Name: "Ali"}, {ID: "mei", Name: "Mei"}, {ID: "jay", Name: "Jay"},
		{ID: "sam", Name: "Sam"}, {ID: "noor", Name: "Noor"}, {ID: "ken", Name: "Ken"},
	}}
	to := func(amounts ...money.Sen) []ledger.Transfer {
		var ts []ledger.Transfer
		for i, a := range amounts {
			ts = append(ts, ledger.Transfer{From: "ali", To: g.Members[i+1].ID, Amount: a})
		}
		return ts
	}
	for _, c := range []struct {
		to          []ledger.Transfer
		title, body string
	}{
		{to(5000), "You owe Mei RM50.00", "In Sri Petaling house. Tap to settle up."},
		{to(105000), "You owe Mei RM1,050.00", "In Sri Petaling house. Tap to settle up."},
		{to(5000, 1000), "You owe RM60.00", "Mei RM50.00 and Jay RM10.00, in Sri Petaling house. Tap to settle up."},
		{to(5000, 1000, 250), "You owe RM62.50", "Mei RM50.00, Jay RM10.00 and Sam RM2.50, in Sri Petaling house. Tap to settle up."},
		{to(5000, 1000, 250, 100), "You owe RM63.50", "Mei RM50.00, Jay RM10.00, Sam RM2.50 and 1 other, in Sri Petaling house. Tap to settle up."},
		{to(5000, 1000, 250, 100, 100), "You owe RM64.50", "Mei RM50.00, Jay RM10.00, Sam RM2.50 and 2 others, in Sri Petaling house. Tap to settle up."},
		{[]ledger.Transfer{{From: "ali", To: "gone", Amount: 100}}, "You owe someone RM1.00", "In Sri Petaling house. Tap to settle up."},
	} {
		n := notification(g, "ali", c.to)
		if n.Title != c.title || n.Body != c.body {
			t.Errorf("got %q, %q\nwant %q, %q", n.Title, n.Body, c.title, c.body)
		}
		if n.URL != "/g/g1" || n.Tag != "eranos-"+ref("g1", "ali") {
			t.Errorf("URL %q, tag %q", n.URL, n.Tag)
		}
	}
}

func TestRefs(t *testing.T) {
	r := ref("group", "member")
	if len(r) != 22 || r == ref("group", "other") || r == ref("other", "member") || r != ref("group", "member") {
		t.Errorf("ref: %q", r)
	}
	// The separator keeps one group and person from standing for another.
	if ref("ab", "c") == ref("a", "bc") {
		t.Error("ref runs the group and the person together")
	}
	if b := browser("https://fcm.googleapis.com/fcm/send/a"); len(b) != 22 || b == browser("https://fcm.googleapis.com/fcm/send/b") {
		t.Errorf("browser: %q", b)
	}
}
