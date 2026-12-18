package ledger

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/Silentt9879/eranos/internal/money"
)

func amounts(shares []Share) []money.Sen {
	out := make([]money.Sen, len(shares))
	for i, s := range shares {
		out[i] = s.Amount
	}
	return out
}

func TestSplitEqual(t *testing.T) {
	abc := []string{"a", "b", "c"}
	tests := []struct {
		name    string
		total   money.Sen
		members []string
		want    []money.Sen
	}{
		{"divides evenly", 900, abc, []money.Sen{300, 300, 300}},
		{"one sen over goes to the first", 1000, abc, []money.Sen{334, 333, 333}},
		{"two sen over go to the first two", 1001, abc, []money.Sen{334, 334, 333}},
		{"one person pays it all", 1250, []string{"a"}, []money.Sen{1250}},
		{"a sen between three", 1, abc, []money.Sen{1, 0, 0}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := SplitEqual(tt.total, tt.members)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(amounts(got), tt.want) {
				t.Fatalf("got %v, want %v", amounts(got), tt.want)
			}
		})
	}
}

func TestSplitByShares(t *testing.T) {
	// Rent of RM2,000, the big room paying double.
	got, err := SplitByShares(200000, []Weight{{"big", 2}, {"b", 1}, {"c", 1}})
	if err != nil || !slices.Equal(amounts(got), []money.Sen{100000, 50000, 50000}) {
		t.Fatalf("rent: %v, %v", amounts(got), err)
	}
	// RM10 at 2:1 is 6.666... and 3.333...: the bigger cut gets the spare sen.
	got, err = SplitByShares(1000, []Weight{{"a", 2}, {"b", 1}})
	if err != nil || !slices.Equal(amounts(got), []money.Sen{667, 333}) {
		t.Fatalf("2:1: %v, %v", amounts(got), err)
	}

	errs := []struct {
		name    string
		total   money.Sen
		weights []Weight
		want    error
	}{
		{"zero total", 0, []Weight{{"a", 1}}, ErrAmount},
		{"nobody", 100, nil, ErrNoMembers},
		{"zero units", 100, []Weight{{"a", 0}}, ErrUnits},
		{"too many units", 100, []Weight{{"a", MaxUnits + 1}}, ErrUnits},
		{"someone twice", 100, []Weight{{"a", 1}, {"a", 2}}, ErrDuplicate},
	}
	for _, tt := range errs {
		if _, err := SplitByShares(tt.total, tt.weights); !errors.Is(err, tt.want) {
			t.Errorf("%s: got %v, want %v", tt.name, err, tt.want)
		}
	}
}

func TestSplitExact(t *testing.T) {
	got, err := SplitExact(5000, []Share{{"a", 3000}, {"b", 0}, {"c", 2000}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []Share{{"a", 3000}, {"c", 2000}}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v (parts of zero dropped)", got, want)
	}
	_, err = SplitExact(5000, []Share{{"a", 3000}, {"b", 1000}})
	if !errors.Is(err, ErrSum) || err.Error() != "the parts don't add up to the total: they add up to 40.00, not 50.00" {
		t.Fatalf("short split: %v", err)
	}
	if _, err := SplitExact(100, []Share{{"a", 0}}); !errors.Is(err, ErrNoMembers) {
		t.Fatalf("all zero: %v", err)
	}
	if _, err := SplitExact(100, []Share{{"a", 150}, {"b", -50}}); !errors.Is(err, ErrNegative) {
		t.Fatalf("negative part: %v", err)
	}
}

func TestBalances(t *testing.T) {
	members := []string{"jay", "ali", "mei"}
	dinner, _ := SplitEqual(9000, members)
	expenses := []Expense{{PaidBy: "jay", Amount: 9000, Shares: dinner}}

	got := Balances(members, expenses, nil)
	want := []Balance{{"jay", 6000}, {"ali", -3000}, {"mei", -3000}}
	if !slices.Equal(got, want) {
		t.Fatalf("after dinner: got %v, want %v", got, want)
	}

	got = Balances(members, expenses, []Payment{{From: "ali", To: "jay", Amount: 3000}})
	want = []Balance{{"jay", 3000}, {"ali", 0}, {"mei", -3000}}
	if !slices.Equal(got, want) {
		t.Fatalf("after Ali pays Jay back: got %v, want %v", got, want)
	}
}

func TestSettleUpPaysExactMatchesDirectly(t *testing.T) {
	// Largest first alone takes four payments here: c pays a 40, d pays b
	// 30, then e pays a 20 and b 10. Paying the exact match first takes three.
	balances := []Balance{{"a", 6000}, {"b", 4000}, {"c", -4000}, {"d", -3000}, {"e", -3000}}
	got := SettleUp(balances)
	want := []Transfer{{"c", "b", 4000}, {"d", "a", 3000}, {"e", "a", 3000}}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	settle(t, balances, got)
}

func TestSettleUpLargestFirst(t *testing.T) {
	balances := []Balance{{"a", 4000}, {"d", 2000}, {"b", -3000}, {"c", -3000}}
	got := SettleUp(balances)
	want := []Transfer{{"b", "a", 3000}, {"c", "d", 2000}, {"c", "a", 1000}}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	settle(t, balances, got)
}

func TestSettleUpNothingOwed(t *testing.T) {
	if got := SettleUp([]Balance{{"a", 0}, {"b", 0}}); len(got) != 0 {
		t.Fatalf("got %v, want no payments", got)
	}
}

// settle checks that the transfers bring every balance to exactly zero.
func settle(t *testing.T, balances []Balance, transfers []Transfer) {
	t.Helper()
	left := map[string]money.Sen{}
	for _, b := range balances {
		left[b.Member] = b.Amount
	}
	for _, tr := range transfers {
		if tr.Amount <= 0 || tr.From == tr.To {
			t.Fatalf("bad transfer %v", tr)
		}
		left[tr.From] += tr.Amount
		left[tr.To] -= tr.Amount
	}
	for m, v := range left {
		if v != 0 {
			t.Fatalf("%s is left at %s after %v", m, v, transfers)
		}
	}
}

// Random tabs: the balances always add to zero, settling up always squares
// everyone, and never takes more payments than one fewer than the people
// with a balance.
func TestRandomTabsAlwaysSettle(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for run := range 2000 {
		n := 2 + rng.IntN(9)
		members := make([]string, n)
		for i := range members {
			members[i] = fmt.Sprintf("m%d", i)
		}
		var expenses []Expense
		for range rng.IntN(25) {
			total := money.Sen(1 + rng.Int64N(200000))
			var in []string
			for _, m := range members {
				if rng.IntN(3) > 0 {
					in = append(in, m)
				}
			}
			if len(in) == 0 {
				in = members[:1]
			}
			shares, err := SplitEqual(total, in)
			if err != nil {
				t.Fatal(err)
			}
			var sum money.Sen
			for _, s := range shares {
				sum += s.Amount
			}
			if sum != total {
				t.Fatalf("run %d: split of %s adds to %s", run, total, sum)
			}
			expenses = append(expenses, Expense{PaidBy: members[rng.IntN(n)], Amount: total, Shares: shares})
		}

		balances := Balances(members, expenses, nil)
		var sum money.Sen
		nonzero := 0
		for _, b := range balances {
			sum += b.Amount
			if b.Amount != 0 {
				nonzero++
			}
		}
		if sum != 0 {
			t.Fatalf("run %d: balances add to %s", run, sum)
		}
		transfers := SettleUp(balances)
		settle(t, balances, transfers)
		if nonzero > 0 && len(transfers) > nonzero-1 {
			t.Fatalf("run %d: %d payments for %d people", run, len(transfers), nonzero)
		}
	}
}
