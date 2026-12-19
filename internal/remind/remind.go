// Package remind nudges anyone who has owed money for a week, with a
// notification on their phone.
//
// A Scheduler checks every minute who is due, claims each one's reminder
// in the store, so that of several checking at once only one queues it,
// and puts it on a queue. A Worker takes reminders off the queue, works out
// again what the person owes, and sends the notification to each of their
// browsers. Only a reminder's who and when travel through the queue; what
// it says is worked out as it's sent.
package remind

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Silentt9879/eranos/internal/ledger"
	"github.com/Silentt9879/eranos/internal/money"
	"github.com/Silentt9879/eranos/internal/store"
)

// myt is Malaysian time, which the sending hours are in. Malaysia has no
// daylight saving time.
var myt = time.FixedZone("MYT", 8*60*60)

// Rules say who is reminded, and when.
type Rules struct {
	// After is how long someone must have owed money to be reminded, and
	// how long after a reminder they can be reminded again.
	After time.Duration
	// Hours are when reminders are sent.
	Hours Hours
	// Least is the least anyone is reminded about, so that nobody is
	// nagged over a few sen.
	Least money.Sen
}

// Default is a reminder a week, between 10 in the morning and 8 at night,
// to anyone who has owed RM1.00 or more all week.
var Default = Rules{After: 7 * 24 * time.Hour, Hours: Hours{From: 10, Until: 20}, Least: 100}

// Hours are the hours of the day, in Malaysia, when reminders are sent:
// from From o'clock until Until o'clock.
type Hours struct{ From, Until int }

// ParseHours reads hours written as "10-20". "0-24" is all day.
func ParseHours(s string) (Hours, error) {
	from, until, ok := strings.Cut(s, "-")
	if ok {
		f, err1 := strconv.Atoi(from)
		u, err2 := strconv.Atoi(until)
		if err1 == nil && err2 == nil && 0 <= f && f < u && u <= 24 {
			return Hours{From: f, Until: u}, nil
		}
	}
	return Hours{}, fmt.Errorf("%q isn't hours of the day, such as 10-20", s)
}

func (h Hours) String() string { return fmt.Sprintf("%d-%d", h.From, h.Until) }

// Open says whether reminders are sent at t.
func (h Hours) Open(t time.Time) bool {
	hour := t.In(myt).Hour()
	return h.From <= hour && hour < h.Until
}

// owedThroughout says whether member owed at least least at since, and at
// every moment after, going by the records as they are now: those added by
// since make up what they owed then, and the ones added later are applied
// in the order they were added. A record changed since it was added counts
// as it is now, and one deleted doesn't count at all.
func owedThroughout(member string, expenses []store.Expense, payments []store.Payment, since time.Time, least money.Sen) bool {
	type change struct {
		at     time.Time
		amount money.Sen
	}
	var changes []change
	for _, e := range expenses {
		var c money.Sen
		if e.PaidBy == member {
			c += e.Amount
		}
		for _, s := range e.Shares {
			if s.Member == member {
				c -= s.Amount
			}
		}
		if c != 0 {
			changes = append(changes, change{e.CreatedAt, c})
		}
	}
	for _, p := range payments {
		switch member {
		case p.From:
			changes = append(changes, change{p.CreatedAt, p.Amount})
		case p.To:
			changes = append(changes, change{p.CreatedAt, -p.Amount})
		}
	}
	slices.SortStableFunc(changes, func(a, b change) int { return a.at.Compare(b.at) })

	var balance money.Sen
	i := 0
	for ; i < len(changes) && !changes[i].at.After(since); i++ {
		balance += changes[i].amount
	}
	if balance > -least {
		return false
	}
	for _, c := range changes[i:] {
		balance += c.amount
		if balance > -least {
			return false
		}
	}
	return true
}

// owing gives the payments the group's settling up suggests member makes.
func owing(member string, g store.Group, expenses []store.Expense, payments []store.Payment) []ledger.Transfer {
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
	var out []ledger.Transfer
	for _, t := range ledger.SettleUp(ledger.Balances(members, le, lp)) {
		if t.From == member {
			out = append(out, t)
		}
	}
	return out
}

// Notification is what a reminder says, as the service worker shows it.
type Notification struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	// URL is the page that tapping the notification opens.
	URL string `json:"url"`
	// Tag has a newer reminder for the same person in the same group
	// replace an older one still showing.
	Tag string `json:"tag"`
}

// named is how many people a reminder names; the rest are counted.
const named = 3

// notification writes the reminder for someone who owes what to says.
func notification(g store.Group, member string, to []ledger.Transfer) Notification {
	name := func(id string) string {
		for _, m := range g.Members {
			if m.ID == id {
				return m.Name
			}
		}
		return "someone"
	}
	n := Notification{URL: "/g/" + g.ID, Tag: "eranos-" + ref(g.ID, member)}
	where := "In " + g.Name + ". Tap to settle up."
	if len(to) == 1 {
		n.Title = "You owe " + name(to[0].To) + " " + rm(to[0].Amount)
		n.Body = where
		return n
	}
	var total money.Sen
	var each []string
	for i, t := range to {
		total += t.Amount
		if i < named {
			each = append(each, name(t.To)+" "+rm(t.Amount))
		}
	}
	if more := len(to) - named; more > 0 {
		others := "others"
		if more == 1 {
			others = "other"
		}
		each = append(each, fmt.Sprintf("%d %s", more, others))
	}
	n.Title = "You owe " + rm(total)
	n.Body = list(each) + ", in " + g.Name + ". Tap to settle up."
	return n
}

// list joins two or more items as "a, b and c".
func list(items []string) string {
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// rm writes an amount as Malaysians do: RM1,050.00.
func rm(a money.Sen) string {
	s, sign := a.String(), ""
	if rest, ok := strings.CutPrefix(s, "-"); ok {
		s, sign = rest, "-"
	}
	whole, sen, _ := strings.Cut(s, ".")
	var b strings.Builder
	for i, d := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(d)
	}
	return sign + "RM" + b.String() + "." + sen
}

// ref stands for one person in one group, where neither the group's ID,
// which is the secret in its link, nor the person's may be shown: in the
// logs, and to the push services. It's 22 letters, digits, - and _.
func ref(groupID, memberID string) string {
	sum := sha256.Sum256([]byte(groupID + "\x00" + memberID))
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

// browser stands for one of someone's browsers, in a Job.
func browser(endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint))
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

// Job is a reminder on the queue.
type Job struct {
	Group  string    `json:"group"`
	Member string    `json:"member"`
	At     time.Time `json:"at"` // when it was claimed
	// Tries is how many times sending it was tried before, and Only, when
	// set, the browsers it still has to reach, by browser().
	Tries int      `json:"tries,omitempty"`
	Only  []string `json:"only,omitempty"`
}

// errJob is a job that can't be read: it goes to the failed queue, rather
// than being tried again.
var errJob = errors.New("not a reminder")
