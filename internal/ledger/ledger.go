// Package ledger is the arithmetic of a shared tab: splitting an expense
// between people, working out what everyone is owed or owes, and suggesting
// payments that settle it. Everything is in whole sen, and every split adds
// up to its total exactly.
package ledger

import (
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/Silentt9879/eranos/internal/money"
)

// Share is one person's part of an expense.
type Share struct {
	Member string    `json:"member"`
	Amount money.Sen `json:"amount"`
}

// Weight is one person's units in a split by shares: rent split 2:1:1 by
// room size gives the big room 2 units and the others 1 each.
type Weight struct {
	Member string `json:"member"`
	Units  int64  `json:"units"`
}

// MaxUnits is the most units one person can have in a split by shares.
const MaxUnits = 1000

var (
	ErrAmount    = errors.New("the amount must be more than zero")
	ErrNoMembers = errors.New("an expense needs at least one person to split it between")
	ErrDuplicate = errors.New("someone appears twice in the split")
	ErrUnits     = fmt.Errorf("shares must be whole numbers from 1 to %d", MaxUnits)
	ErrNegative  = errors.New("nobody's part can be below zero")
	ErrSum       = errors.New("the parts don't add up to the total")
)

// SplitEqual splits total equally. When it doesn't divide evenly, the sen
// left over go one each to the first people listed: RM10 between three is
// 3.34, 3.33 and 3.33.
func SplitEqual(total money.Sen, members []string) ([]Share, error) {
	weights := make([]Weight, len(members))
	for i, m := range members {
		weights[i] = Weight{Member: m, Units: 1}
	}
	return SplitByShares(total, weights)
}

// SplitByShares splits total in proportion to each person's units. Each
// part is rounded down to the sen; the sen left over go one each to the
// parts that were rounded down the most, and on a tie to whoever is listed
// first. So the result is always the same for the same input, and always
// adds up to total.
func SplitByShares(total money.Sen, weights []Weight) ([]Share, error) {
	if total <= 0 {
		return nil, ErrAmount
	}
	if len(weights) == 0 {
		return nil, ErrNoMembers
	}
	seen := make(map[string]bool, len(weights))
	var units int64
	for _, w := range weights {
		if w.Units < 1 || w.Units > MaxUnits {
			return nil, ErrUnits
		}
		if seen[w.Member] {
			return nil, ErrDuplicate
		}
		seen[w.Member] = true
		units += w.Units
	}

	shares := make([]Share, len(weights))
	cut := make([]int64, len(weights)) // what rounding down took off, in 1/units of a sen
	var given money.Sen
	for i, w := range weights {
		exact := int64(total) * w.Units
		shares[i] = Share{Member: w.Member, Amount: money.Sen(exact / units)}
		cut[i] = exact % units
		given += shares[i].Amount
	}
	order := make([]int, len(weights))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return cut[order[a]] > cut[order[b]] })
	for _, i := range order[:int(total-given)] {
		shares[i].Amount++
	}
	return shares, nil
}

// SplitExact checks a split where each person's part is given, and that the
// parts add up to total. Parts of zero are dropped.
func SplitExact(total money.Sen, parts []Share) ([]Share, error) {
	if total <= 0 {
		return nil, ErrAmount
	}
	seen := make(map[string]bool, len(parts))
	var sum money.Sen
	out := make([]Share, 0, len(parts))
	for _, p := range parts {
		if p.Amount < 0 {
			return nil, ErrNegative
		}
		if seen[p.Member] {
			return nil, ErrDuplicate
		}
		seen[p.Member] = true
		sum += p.Amount
		if p.Amount > 0 {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, ErrNoMembers
	}
	if sum != total {
		return nil, fmt.Errorf("%w: they add up to %s, not %s", ErrSum, sum, total)
	}
	return out, nil
}

// Expense is what the ledger needs of an expense: who paid, how much, and
// who owes what of it. Its shares must add up to its amount.
type Expense struct {
	PaidBy string
	Amount money.Sen
	Shares []Share
}

// Payment is money one person handed another to settle up.
type Payment struct {
	From, To string
	Amount   money.Sen
}

// Balance is one person's net position: above zero the others owe them,
// below zero they owe the others.
type Balance struct {
	Member string    `json:"member"`
	Amount money.Sen `json:"amount"`
}

// Balances works out everyone's balance, in the order members are given.
// Whoever paid an expense is owed all of it, less their own share; everyone
// else in the split owes their share. A payment cuts what the payer owes and
// what the payee is owed by the same amount. Each expense and payment adds
// to zero, so the balances always do too.
func Balances(members []string, expenses []Expense, payments []Payment) []Balance {
	net := make(map[string]money.Sen, len(members))
	for _, e := range expenses {
		net[e.PaidBy] += e.Amount
		for _, s := range e.Shares {
			net[s.Member] -= s.Amount
		}
	}
	for _, p := range payments {
		net[p.From] += p.Amount
		net[p.To] -= p.Amount
	}
	out := make([]Balance, len(members))
	for i, m := range members {
		out[i] = Balance{Member: m, Amount: net[m]}
	}
	return out
}

// Transfer is one suggested payment towards settling up.
type Transfer struct {
	From   string    `json:"from"`
	To     string    `json:"to"`
	Amount money.Sen `json:"amount"`
}

type party struct {
	member string
	left   money.Sen // still to pay, or still to be paid
}

// SettleUp suggests payments that bring every balance to zero. First,
// anyone who owes exactly what someone else is owed pays them directly;
// then whoever owes the most pays whoever is owed the most, as much as they
// can, until everyone is square. Each payment clears at least one person,
// so it never takes more payments than one fewer than the people involved.
// (The true fewest payments is a much harder problem to compute; this is the
// usual answer, and it is close.) Ties go to whoever comes first.
func SettleUp(balances []Balance) []Transfer {
	var owe, owed []*party
	for _, b := range balances {
		switch {
		case b.Amount < 0:
			owe = append(owe, &party{b.Member, -b.Amount})
		case b.Amount > 0:
			owed = append(owed, &party{b.Member, b.Amount})
		}
	}
	var out []Transfer
	pay := func(from, to *party, amount money.Sen) {
		out = append(out, Transfer{From: from.member, To: to.member, Amount: amount})
		from.left -= amount
		to.left -= amount
	}
	for _, d := range owe {
		i := slices.IndexFunc(owed, func(c *party) bool { return c.left == d.left })
		if i >= 0 {
			pay(d, owed[i], d.left)
		}
	}
	for {
		d, c := most(owe), most(owed)
		if d == nil || c == nil {
			return out
		}
		pay(d, c, min(d.left, c.left))
	}
}

// most returns the party with the most left, or nil when nobody has any.
func most(ps []*party) *party {
	var best *party
	for _, p := range ps {
		if p.left > 0 && (best == nil || p.left > best.left) {
			best = p
		}
	}
	return best
}
