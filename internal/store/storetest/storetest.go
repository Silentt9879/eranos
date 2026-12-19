// Package storetest holds the tests that every store.Store must pass, so
// that all of them behave alike: the store in memory, and any that keep the
// data in a database.
//
// A store's own tests call Run with a way to get a store:
//
//	func TestMemory(t *testing.T) {
//		storetest.Run(t, func(*testing.T) store.Store { return store.NewMemory() })
//	}
package storetest

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Silentt9879/eranos/internal/ledger"
	"github.com/Silentt9879/eranos/internal/money"
	"github.com/Silentt9879/eranos/internal/store"
)

// Run runs every test, each on a store from newStore. The tests only touch
// groups they make themselves, so newStore may hand out a store that
// already holds data, and may hand out the same one every time.
func Run(t *testing.T, newStore func(t *testing.T) store.Store) {
	tests := []struct {
		name string
		run  func(t *testing.T, s store.Store)
	}{
		{"GroupsComeBackAsSaved", groupsComeBackAsSaved},
		{"GroupIDsAreHardToGuess", groupIDsAreHardToGuess},
		{"EmptyListsAreNotNil", emptyListsAreNotNil},
		{"UnknownGroupIsNotFound", unknownGroupIsNotFound},
		{"NamesAreUniqueIgnoringCase", namesAreUniqueIgnoringCase},
		{"NamesStayUniqueWhenAddedAtOnce", namesStayUniqueWhenAddedAtOnce},
		{"GroupsHoldAtMostMaxMembers", groupsHoldAtMostMaxMembers},
		{"MembersMustBeInTheGroup", membersMustBeInTheGroup},
		{"RecordsComeBackAsSavedOldestFirst", recordsComeBackAsSavedOldestFirst},
		{"ReturnedDataIsACopy", returnedDataIsACopy},
		{"KeysAreKeptApartByGroupAndKind", keysAreKeptApartByGroupAndKind},
		{"ExpensesCanBeChanged", expensesCanBeChanged},
		{"StaleChangesAreRefused", staleChangesAreRefused},
		{"ChangesAtOnceOneWins", changesAtOnceOneWins},
		{"ChangesMustNameMembers", changesMustNameMembers},
		{"DeletedRecordsAreGone", deletedRecordsAreGone},
		{"ChangesStayInTheirGroup", changesStayInTheirGroup},
	}
	tests = append(tests, reminderTests...)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, newStore(t)) })
	}

	// Expenses and payments follow the same idempotency rules.
	idempotencyTests := []struct {
		name string
		run  func(t *testing.T, s store.Store, k kind)
	}{
		{"RetriesAtOnceSaveOnce", retriesAtOnceSaveOnce},
		{"KeyReusedForADifferentRequest", keyReusedForADifferentRequest},
		{"NoKeyMeansEveryRequestIsNew", noKeyMeansEveryRequestIsNew},
		{"RefusedRequestLeavesItsKeyUnused", refusedRequestLeavesItsKeyUnused},
		{"DeletedRecordKeepsItsKey", deletedRecordKeepsItsKey},
	}
	for _, k := range kinds {
		t.Run(k.name, func(t *testing.T) {
			for _, tt := range idempotencyTests {
				t.Run(tt.name, func(t *testing.T) { tt.run(t, newStore(t), k) })
			}
		})
	}
}

// A group comes back as it was saved: its name, and its people in the
// order they joined. Eight people, so a store that returns them in another
// order, such as by ID, is very unlikely to pass by chance. The names
// aren't all plain ASCII, so a database must store them in full UTF-8.
func groupsComeBackAsSaved(t *testing.T, s store.Store) {
	ctx := t.Context()
	const name = "Sri Petaling house 🏠"
	names := []string{"Jay", "Ali", "Mei", "Priya", "Wei Ling", "Hafiz", "Zoë", "美玲"}

	g, err := s.CreateGroup(ctx, name, names[:6])
	if err != nil {
		t.Fatal(err)
	}
	checkCreatedAt(t, "the group", g.CreatedAt)
	want := g.Members
	for _, n := range names[6:] {
		m, err := s.AddMember(ctx, g.ID, n)
		if err != nil {
			t.Fatalf("adding %s: %v", n, err)
		}
		want = append(want, m)
	}

	got, err := s.Group(ctx, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != g.ID || got.Name != name || !got.CreatedAt.Equal(g.CreatedAt) {
		t.Errorf("got group %q %q made %v, want %q %q made %v",
			got.ID, got.Name, got.CreatedAt, g.ID, name, g.CreatedAt)
	}
	if !slices.Equal(got.Members, want) {
		t.Errorf("got members %v, want %v", got.Members, want)
	}
	for i, m := range want {
		if m.ID == "" || m.Name != names[i] {
			t.Errorf("member %d is %+v, want %s with an ID", i, m, names[i])
		}
	}
}

// A group's ID is the secret in its link, so it must be long and random,
// never a counter. 22 characters is enough for 128 bits even in base 64.
func groupIDsAreHardToGuess(t *testing.T, s store.Store) {
	a, b := newGroup(t, s), newGroup(t, s)
	for _, id := range []string{a.ID, b.ID} {
		if len(id) < 22 {
			t.Errorf("group ID %q is too short to be a secret", id)
		}
	}
	if a.ID == b.ID {
		t.Error("two groups got the same ID")
	}
}

// A group with nobody in it, or with nothing spent yet, has empty lists,
// not nil ones. The API sends them on as they are, and a client expects []
// in the JSON, not null.
func emptyListsAreNotNil(t *testing.T, s store.Store) {
	ctx := t.Context()
	g := newGroup(t, s)
	if g.Members == nil {
		t.Error("CreateGroup gave nil members")
	}
	got, err := s.Group(ctx, g.ID)
	if err != nil || got.Members == nil {
		t.Errorf("Group gave members %v, err %v; want an empty list", got.Members, err)
	}
	expenses, err := s.Expenses(ctx, g.ID)
	if err != nil || expenses == nil {
		t.Errorf("Expenses gave %v, err %v; want an empty list", expenses, err)
	}
	payments, err := s.Payments(ctx, g.ID)
	if err != nil || payments == nil {
		t.Errorf("Payments gave %v, err %v; want an empty list", payments, err)
	}
}

// Every call about a group that doesn't exist says so, even when the
// people it names are real members of some other group.
func unknownGroupIsNotFound(t *testing.T, s store.Store) {
	ctx := t.Context()
	g := newGroup(t, s, "Jay", "Ali")
	jay, ali := g.Members[0].ID, g.Members[1].ID
	const unknown = "NOSUCHGROUPNOSUCHGROUP0000"

	calls := []struct {
		name string
		call func() error
	}{
		{"Group", func() error { _, err := s.Group(ctx, unknown); return err }},
		{"AddMember", func() error { _, err := s.AddMember(ctx, unknown, "Mei"); return err }},
		{"AddExpense", func() error {
			_, _, err := s.AddExpense(ctx, unknown, expense(jay, jay, ali), store.Idempotency{})
			return err
		}},
		{"Expenses", func() error { _, err := s.Expenses(ctx, unknown); return err }},
		{"AddPayment", func() error {
			_, _, err := s.AddPayment(ctx, unknown, payment(jay, ali), store.Idempotency{})
			return err
		}},
		{"Payments", func() error { _, err := s.Payments(ctx, unknown); return err }},
		{"UpdateExpense", func() error {
			_, err := s.UpdateExpense(ctx, unknown, unknown, 1, expense(jay, jay, ali))
			return err
		}},
		{"DeleteExpense", func() error { return s.DeleteExpense(ctx, unknown, unknown, 1) }},
		{"DeletePayment", func() error { return s.DeletePayment(ctx, unknown, unknown) }},
	}
	for _, c := range calls {
		if err := c.call(); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: %v, want ErrNotFound", c.name, err)
		}
	}
}

// Two people whose names differ only in case can't be told apart, so a
// group can't have both. Accents do tell names apart: Zoe and Zoë are two
// people. And the same name in another group is someone else.
func namesAreUniqueIgnoringCase(t *testing.T, s store.Store) {
	ctx := t.Context()
	if _, err := s.CreateGroup(ctx, "House", []string{"Ali", "ali"}); !errors.Is(err, store.ErrNameTaken) {
		t.Errorf("two Alis at the start: %v, want ErrNameTaken", err)
	}
	g := newGroup(t, s, "Ali", "Zoë")
	for _, n := range []string{"ALI", "ali", "ZOË", "zoë"} {
		if _, err := s.AddMember(ctx, g.ID, n); !errors.Is(err, store.ErrNameTaken) {
			t.Errorf("adding %s: %v, want ErrNameTaken", n, err)
		}
	}
	if _, err := s.AddMember(ctx, g.ID, "Zoe"); err != nil {
		t.Errorf("adding Zoe beside Zoë: %v, want two people", err)
	}
	if _, err := s.CreateGroup(ctx, "Trip", []string{"Ali", "Zoë"}); err != nil {
		t.Errorf("the same names in another group: %v", err)
	}
}

// Twenty people add the same housemate at once, spelled in different
// cases: one is added, and the rest are told the name is taken.
func namesStayUniqueWhenAddedAtOnce(t *testing.T, s store.Store) {
	ctx := t.Context()
	g := newGroup(t, s, "Jay")
	spellings := []string{"Ali", "ALI", "ali", "aLi"}

	errs := make([]error, 20)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { _, errs[i] = s.AddMember(ctx, g.ID, spellings[i%len(spellings)]) })
	}
	wg.Wait()

	added := 0
	for _, err := range errs {
		switch {
		case err == nil:
			added++
		case !errors.Is(err, store.ErrNameTaken):
			t.Errorf("adding Ali: %v", err)
		}
	}
	if added != 1 {
		t.Errorf("Ali was added %d times, want once", added)
	}
	if got := members(t, s, g.ID); len(got) != 2 {
		t.Errorf("the group has %d people, want 2", len(got))
	}
}

// A group holds at most store.MaxMembers people, also when several join at
// once and there is room for only one more.
func groupsHoldAtMostMaxMembers(t *testing.T, s store.Store) {
	ctx := t.Context()
	if _, err := s.CreateGroup(ctx, "House", people(store.MaxMembers+1)); !errors.Is(err, store.ErrGroupFull) {
		t.Errorf("making a group of %d: %v, want ErrGroupFull", store.MaxMembers+1, err)
	}

	g := newGroup(t, s, people(store.MaxMembers-1)...)
	errs := make([]error, 10)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { _, errs[i] = s.AddMember(ctx, g.ID, fmt.Sprintf("Latecomer %d", i+1)) })
	}
	wg.Wait()

	added := 0
	for _, err := range errs {
		switch {
		case err == nil:
			added++
		case !errors.Is(err, store.ErrGroupFull):
			t.Errorf("joining: %v", err)
		}
	}
	if added != 1 {
		t.Errorf("%d joined, want 1", added)
	}
	if got := members(t, s, g.ID); len(got) != store.MaxMembers {
		t.Errorf("the group has %d people, want %d", len(got), store.MaxMembers)
	}
}

// Everyone an expense or a payment names must be in its group: who paid,
// everyone sharing it, and who was paid. Someone from another group is
// refused, and nothing is saved.
func membersMustBeInTheGroup(t *testing.T, s store.Store) {
	ctx := t.Context()
	g := newGroup(t, s, "Jay", "Ali")
	jay, ali := g.Members[0].ID, g.Members[1].ID
	mei := newGroup(t, s, "Mei").Members[0].ID

	expenses := []struct {
		name string
		e    store.Expense
	}{
		{"paid for by someone from another group", expense(mei, jay, ali)},
		{"shared with someone from another group", expense(jay, jay, mei)},
	}
	for _, tt := range expenses {
		if _, _, err := s.AddExpense(ctx, g.ID, tt.e, store.Idempotency{}); !errors.Is(err, store.ErrNotMember) {
			t.Errorf("an expense %s: %v, want ErrNotMember", tt.name, err)
		}
	}
	payments := []struct {
		name string
		p    store.Payment
	}{
		{"from someone in another group", payment(mei, jay)},
		{"to someone in another group", payment(jay, mei)},
	}
	for _, tt := range payments {
		if _, _, err := s.AddPayment(ctx, g.ID, tt.p, store.Idempotency{}); !errors.Is(err, store.ErrNotMember) {
			t.Errorf("a payment %s: %v, want ErrNotMember", tt.name, err)
		}
	}

	if e, _ := s.Expenses(ctx, g.ID); len(e) != 0 {
		t.Errorf("%d expenses were saved, want none", len(e))
	}
	if p, _ := s.Payments(ctx, g.ID); len(p) != 0 {
		t.Errorf("%d payments were saved, want none", len(p))
	}
}

// Expenses and payments come back exactly as they were saved, oldest
// first, and what AddExpense and AddPayment return is what later reads
// return. Six of each, saved faster than the clock ticks, so a store that
// orders them by time alone, or by ID, is very unlikely to pass by chance.
func recordsComeBackAsSavedOldestFirst(t *testing.T, s store.Store) {
	ctx := t.Context()
	g := newGroup(t, s, "Jay", "Ali", "Mei")
	// The shares go against the order of their IDs: a store must keep the
	// order it was given, not sort them.
	ids := []string{g.Members[0].ID, g.Members[1].ID, g.Members[2].ID}
	slices.Sort(ids)
	slices.Reverse(ids)

	var expenses []store.Expense
	for i := range 6 {
		e := store.Expense{
			Description: fmt.Sprintf("Groceries 🛒 week %d, 超市", i+1),
			Amount:      money.Sen(3000 + i),
			PaidBy:      ids[i%3],
			SpentOn:     fmt.Sprintf("2026-12-%02d", i+1),
			Shares: []ledger.Share{
				{Member: ids[0], Amount: money.Sen(1000 + i)},
				{Member: ids[1], Amount: 1000},
				{Member: ids[2], Amount: 1000},
			},
		}
		saved, replayed, err := s.AddExpense(ctx, g.ID, e, store.Idempotency{})
		if err != nil || replayed {
			t.Fatalf("expense %d: replayed %v, err %v", i, replayed, err)
		}
		checkCreatedAt(t, fmt.Sprintf("expense %d", i), saved.CreatedAt)
		want := e
		want.ID, want.CreatedAt, want.Version = saved.ID, saved.CreatedAt, 1
		if saved.ID == "" || !sameExpense(saved, want) {
			t.Errorf("expense %d: saved %+v, want %+v with an ID", i, saved, want)
		}
		expenses = append(expenses, saved)
	}

	var payments []store.Payment
	for i := range 6 {
		p := store.Payment{
			From:   ids[i%3],
			To:     ids[(i+1)%3],
			Amount: money.Sen(500 + i),
			PaidOn: fmt.Sprintf("2026-12-%02d", 11+i),
		}
		saved, replayed, err := s.AddPayment(ctx, g.ID, p, store.Idempotency{})
		if err != nil || replayed {
			t.Fatalf("payment %d: replayed %v, err %v", i, replayed, err)
		}
		checkCreatedAt(t, fmt.Sprintf("payment %d", i), saved.CreatedAt)
		want := p
		want.ID, want.CreatedAt = saved.ID, saved.CreatedAt
		if saved.ID == "" || !samePayment(saved, want) {
			t.Errorf("payment %d: saved %+v, want %+v with an ID", i, saved, want)
		}
		payments = append(payments, saved)
	}

	gotExpenses, err := s.Expenses(ctx, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(gotExpenses, expenses, sameExpense) {
		t.Errorf("Expenses gave\n%+v\nwant\n%+v", gotExpenses, expenses)
	}
	gotPayments, err := s.Payments(ctx, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(gotPayments, payments, samePayment) {
		t.Errorf("Payments gave\n%+v\nwant\n%+v", gotPayments, payments)
	}

	seen := map[string]bool{}
	for _, e := range expenses {
		seen[e.ID] = true
	}
	for _, p := range payments {
		seen[p.ID] = true
	}
	if len(seen) != len(expenses)+len(payments) {
		t.Error("two records got the same ID")
	}
}

// Changing what a store returns, or what was passed to it, doesn't change
// what it keeps.
func returnedDataIsACopy(t *testing.T, s store.Store) {
	ctx := t.Context()
	g := newGroup(t, s, "Jay", "Ali")
	jay, ali := g.Members[0].ID, g.Members[1].ID
	g.Members[0].Name = "changed"
	if got := members(t, s, g.ID); got[0].Name != "Jay" {
		t.Error("changing a returned group changed the stored one")
	}

	e := expense(jay, jay, ali)
	want := slices.Clone(e.Shares)
	saved, _, err := s.AddExpense(ctx, g.ID, e, store.Idempotency{})
	if err != nil {
		t.Fatal(err)
	}
	e.Shares[0].Amount = 1
	saved.Shares[1].Amount = 2
	listed, err := s.Expenses(ctx, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	listed[0].Shares[0].Member = "changed"

	again, err := s.Expenses(ctx, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(again[0].Shares, want) {
		t.Errorf("shares are %v after changing copies of them, want %v", again[0].Shares, want)
	}

	change := expense(ali, jay, ali)
	want = slices.Clone(change.Shares)
	changed, err := s.UpdateExpense(ctx, g.ID, saved.ID, 1, change)
	if err != nil {
		t.Fatal(err)
	}
	change.Shares[0].Amount = 1
	changed.Shares[1].Amount = 2
	again, err = s.Expenses(ctx, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(again[0].Shares, want) {
		t.Errorf("shares are %v after changing copies of the changed ones, want %v", again[0].Shares, want)
	}
}

// A key belongs to one group and one kind of record. The same key on an
// expense and on a payment, or in two groups, makes different requests,
// and each is saved.
func keysAreKeptApartByGroupAndKind(t *testing.T, s store.Store) {
	ctx := t.Context()
	const key = "the same key"
	for i, g := range []store.Group{newGroup(t, s, "Jay", "Ali"), newGroup(t, s, "Mei", "Wei")} {
		x, y := g.Members[0].ID, g.Members[1].ID
		idem := store.Idempotency{Key: key, Fingerprint: fmt.Sprintf("an expense in group %d", i)}
		if _, replayed, err := s.AddExpense(ctx, g.ID, expense(x, x, y), idem); err != nil || replayed {
			t.Errorf("an expense in group %d: replayed %v, err %v; want it saved", i, replayed, err)
		}
		idem.Fingerprint = fmt.Sprintf("a payment in group %d", i)
		if _, replayed, err := s.AddPayment(ctx, g.ID, payment(x, y), idem); err != nil || replayed {
			t.Errorf("a payment in group %d: replayed %v, err %v; want it saved", i, replayed, err)
		}
	}
}

// An expense can be changed: everything it says, and how it is split. It
// keeps its ID, when it was added and its place in the list, and its
// version goes up by one with each change.
func expensesCanBeChanged(t *testing.T, s store.Store) {
	ctx := t.Context()
	g := newGroup(t, s, "Jay", "Ali", "Mei")
	jay, ali, mei := g.Members[0].ID, g.Members[1].ID, g.Members[2].ID
	var added []store.Expense
	for range 3 {
		e, _, err := s.AddExpense(ctx, g.ID, expense(jay, jay, ali), store.Idempotency{})
		if err != nil {
			t.Fatal(err)
		}
		added = append(added, e)
	}
	first := added[0]

	// Who shares it changes, and so does their order.
	change := store.Expense{
		Description: "Groceries and a durian 🍈",
		Amount:      4501,
		PaidBy:      mei,
		SpentOn:     "2026-11-30",
		Shares: []ledger.Share{
			{Member: mei, Amount: 1501},
			{Member: jay, Amount: 1500},
			{Member: ali, Amount: 1500},
		},
	}
	for version := int64(1); version <= 2; version++ {
		changed, err := s.UpdateExpense(ctx, g.ID, first.ID, version, change)
		if err != nil {
			t.Fatalf("changing version %d: %v", version, err)
		}
		want := change
		want.ID, want.CreatedAt, want.Version = first.ID, first.CreatedAt, version+1
		if !sameExpense(changed, want) {
			t.Errorf("changing version %d gave %+v, want %+v", version, changed, want)
		}
		added[0] = changed
		change.Description += " again"
		change.Shares = change.Shares[1:]
		change.Amount = 3000
	}

	got, err := s.Expenses(ctx, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(got, added, sameExpense) {
		t.Errorf("Expenses gave\n%+v\nwant\n%+v", got, added)
	}
}

// A change or a delete made to an expense as it was before someone else
// changed it is refused, and leaves the expense as the other change left
// it. Otherwise the change someone else made would be lost unseen.
func staleChangesAreRefused(t *testing.T, s store.Store) {
	ctx := t.Context()
	g := newGroup(t, s, "Jay", "Ali")
	jay, ali := g.Members[0].ID, g.Members[1].ID
	e, _, err := s.AddExpense(ctx, g.ID, expense(jay, jay, ali), store.Idempotency{})
	if err != nil {
		t.Fatal(err)
	}
	theirs := expense(ali, jay, ali)
	theirs.Description = "Their change"
	if _, err := s.UpdateExpense(ctx, g.ID, e.ID, 1, theirs); err != nil {
		t.Fatal(err)
	}

	for _, version := range []int64{0, 1, 3} {
		mine := expense(jay, jay)
		mine.Description = "My change"
		if _, err := s.UpdateExpense(ctx, g.ID, e.ID, version, mine); !errors.Is(err, store.ErrConflict) {
			t.Errorf("changing version %d of 2: %v, want ErrConflict", version, err)
		}
		if err := s.DeleteExpense(ctx, g.ID, e.ID, version); !errors.Is(err, store.ErrConflict) {
			t.Errorf("deleting version %d of 2: %v, want ErrConflict", version, err)
		}
	}
	got, err := s.Expenses(ctx, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Description != "Their change" || got[0].Version != 2 {
		t.Errorf("Expenses gave %+v, want their change, at version 2", got)
	}
}

// Twenty people change or delete the same expense at once, each from
// version 1: one of them wins. The rest are told it changed, or, if the
// winner deleted it, that it's gone.
func changesAtOnceOneWins(t *testing.T, s store.Store) {
	ctx := t.Context()
	g := newGroup(t, s, "Jay", "Ali")
	jay, ali := g.Members[0].ID, g.Members[1].ID
	e, _, err := s.AddExpense(ctx, g.ID, expense(jay, jay, ali), store.Idempotency{})
	if err != nil {
		t.Fatal(err)
	}

	errs := make([]error, 20)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			if i%2 == 1 {
				errs[i] = s.DeleteExpense(ctx, g.ID, e.ID, 1)
				return
			}
			change := expense(jay, jay, ali)
			change.Description = fmt.Sprintf("Change %d", i)
			_, errs[i] = s.UpdateExpense(ctx, g.ID, e.ID, 1, change)
		})
	}
	wg.Wait()

	winner := slices.IndexFunc(errs, func(err error) bool { return err == nil })
	if winner < 0 {
		t.Fatalf("nobody won: %v", errs)
	}
	deleted := winner%2 == 1
	for i, err := range errs {
		switch {
		case i == winner:
		case err == nil:
			t.Errorf("changes %d and %d both won", winner, i)
		case deleted && !errors.Is(err, store.ErrNotFound):
			t.Errorf("change %d after a delete: %v, want ErrNotFound", i, err)
		case !deleted && !errors.Is(err, store.ErrConflict):
			t.Errorf("change %d after a change: %v, want ErrConflict", i, err)
		}
	}

	got, err := s.Expenses(ctx, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	switch {
	case deleted && len(got) != 0:
		t.Errorf("deleted, but Expenses gave %+v", got)
	case !deleted && (len(got) != 1 || got[0].Description != fmt.Sprintf("Change %d", winner) || got[0].Version != 2):
		t.Errorf("Expenses gave %+v, want change %d at version 2", got, winner)
	}
}

// A change can't name someone from outside the group, as who paid or as
// someone sharing the expense. It is refused, and the expense stays as it
// was.
func changesMustNameMembers(t *testing.T, s store.Store) {
	ctx := t.Context()
	g := newGroup(t, s, "Jay", "Ali")
	jay, ali := g.Members[0].ID, g.Members[1].ID
	mei := newGroup(t, s, "Mei").Members[0].ID
	e, _, err := s.AddExpense(ctx, g.ID, expense(jay, jay, ali), store.Idempotency{})
	if err != nil {
		t.Fatal(err)
	}

	for _, change := range []store.Expense{expense(mei, jay, ali), expense(jay, jay, mei)} {
		if _, err := s.UpdateExpense(ctx, g.ID, e.ID, 1, change); !errors.Is(err, store.ErrNotMember) {
			t.Errorf("a change naming someone from another group: %v, want ErrNotMember", err)
		}
	}
	got, err := s.Expenses(ctx, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !sameExpense(got[0], e) {
		t.Errorf("Expenses gave %+v, want %+v as it was", got, e)
	}
}

// A deleted expense or payment is left out of the lists, so it counts in
// no one's balance, and the others stay. It can't be changed or deleted
// again.
func deletedRecordsAreGone(t *testing.T, s store.Store) {
	ctx := t.Context()
	g := newGroup(t, s, "Jay", "Ali")
	jay, ali := g.Members[0].ID, g.Members[1].ID
	var expenses []store.Expense
	var payments []store.Payment
	for range 3 {
		e, _, err := s.AddExpense(ctx, g.ID, expense(jay, jay, ali), store.Idempotency{})
		if err != nil {
			t.Fatal(err)
		}
		p, _, err := s.AddPayment(ctx, g.ID, payment(ali, jay), store.Idempotency{})
		if err != nil {
			t.Fatal(err)
		}
		expenses, payments = append(expenses, e), append(payments, p)
	}

	if err := s.DeleteExpense(ctx, g.ID, expenses[1].ID, 1); err != nil {
		t.Fatalf("deleting an expense: %v", err)
	}
	if err := s.DeletePayment(ctx, g.ID, payments[1].ID); err != nil {
		t.Fatalf("deleting a payment: %v", err)
	}
	gotExpenses, err := s.Expenses(ctx, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := slices.Delete(slices.Clone(expenses), 1, 2); !slices.EqualFunc(gotExpenses, want, sameExpense) {
		t.Errorf("Expenses gave\n%+v\nwant\n%+v", gotExpenses, want)
	}
	gotPayments, err := s.Payments(ctx, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := slices.Delete(slices.Clone(payments), 1, 2); !slices.EqualFunc(gotPayments, want, samePayment) {
		t.Errorf("Payments gave\n%+v\nwant\n%+v", gotPayments, want)
	}

	if _, err := s.UpdateExpense(ctx, g.ID, expenses[1].ID, 1, expense(jay, jay)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("changing a deleted expense: %v, want ErrNotFound", err)
	}
	if err := s.DeleteExpense(ctx, g.ID, expenses[1].ID, 1); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleting an expense again: %v, want ErrNotFound", err)
	}
	if err := s.DeletePayment(ctx, g.ID, payments[1].ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleting a payment again: %v, want ErrNotFound", err)
	}
}

// An expense or a payment is changed or deleted only through its own
// group: another group's link doesn't reach it, even when the people in
// the change are in that other group.
func changesStayInTheirGroup(t *testing.T, s store.Store) {
	ctx := t.Context()
	g, other := newGroup(t, s, "Jay", "Ali"), newGroup(t, s, "Mei", "Wei")
	jay, ali := g.Members[0].ID, g.Members[1].ID
	mei, wei := other.Members[0].ID, other.Members[1].ID
	e, _, err := s.AddExpense(ctx, g.ID, expense(jay, jay, ali), store.Idempotency{})
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := s.AddPayment(ctx, g.ID, payment(ali, jay), store.Idempotency{})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.UpdateExpense(ctx, other.ID, e.ID, 1, expense(mei, mei, wei)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("changing it through another group: %v, want ErrNotFound", err)
	}
	if err := s.DeleteExpense(ctx, other.ID, e.ID, 1); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleting it through another group: %v, want ErrNotFound", err)
	}
	if err := s.DeletePayment(ctx, other.ID, p.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleting a payment through another group: %v, want ErrNotFound", err)
	}
	// A payment's ID is no expense's, and the other way round.
	if err := s.DeleteExpense(ctx, g.ID, p.ID, 1); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleting a payment as an expense: %v, want ErrNotFound", err)
	}
	if err := s.DeletePayment(ctx, g.ID, e.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleting an expense as a payment: %v, want ErrNotFound", err)
	}

	if got, _ := s.Expenses(ctx, g.ID); len(got) != 1 || !sameExpense(got[0], e) {
		t.Errorf("Expenses gave %+v, want %+v as it was", got, e)
	}
	if got, _ := s.Payments(ctx, g.ID); len(got) != 1 || !samePayment(got[0], p) {
		t.Errorf("Payments gave %+v, want %+v as it was", got, p)
	}
}

// A kind is expenses or payments. Both follow the same idempotency rules,
// so the tests of those run for each.
type kind struct {
	name string
	// add saves a record in g paid for by payer, and the group's second
	// member: payer must be the first for it to be accepted.
	add func(ctx context.Context, s store.Store, g store.Group, payer string, idem store.Idempotency) (id string, replayed bool, err error)
	// list gives the IDs of g's records, oldest first.
	list func(ctx context.Context, s store.Store, groupID string) ([]string, error)
	// remove deletes a record that was never changed.
	remove func(ctx context.Context, s store.Store, groupID, id string) error
}

var kinds = []kind{
	{
		name: "Expenses",
		add: func(ctx context.Context, s store.Store, g store.Group, payer string, idem store.Idempotency) (string, bool, error) {
			e, replayed, err := s.AddExpense(ctx, g.ID, expense(payer, g.Members[0].ID, g.Members[1].ID), idem)
			return e.ID, replayed, err
		},
		list: func(ctx context.Context, s store.Store, groupID string) ([]string, error) {
			expenses, err := s.Expenses(ctx, groupID)
			var ids []string
			for _, e := range expenses {
				ids = append(ids, e.ID)
			}
			return ids, err
		},
		remove: func(ctx context.Context, s store.Store, groupID, id string) error {
			return s.DeleteExpense(ctx, groupID, id, 1)
		},
	},
	{
		name: "Payments",
		add: func(ctx context.Context, s store.Store, g store.Group, payer string, idem store.Idempotency) (string, bool, error) {
			p, replayed, err := s.AddPayment(ctx, g.ID, payment(payer, g.Members[1].ID), idem)
			return p.ID, replayed, err
		},
		list: func(ctx context.Context, s store.Store, groupID string) ([]string, error) {
			payments, err := s.Payments(ctx, groupID)
			var ids []string
			for _, p := range payments {
				ids = append(ids, p.ID)
			}
			return ids, err
		},
		remove: func(ctx context.Context, s store.Store, groupID, id string) error {
			return s.DeletePayment(ctx, groupID, id)
		},
	},
}

// Fifty copies of the same request at once, as from a flaky connection
// retrying: one record is saved, and every copy gets that one back.
func retriesAtOnceSaveOnce(t *testing.T, s store.Store, k kind) {
	ctx := t.Context()
	g := newGroup(t, s, "Jay", "Ali")
	idem := store.Idempotency{Key: "k1", Fingerprint: "f1"}

	ids := make([]string, 50)
	replays := make([]bool, 50)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() {
			var err error
			if ids[i], replays[i], err = k.add(ctx, s, g, g.Members[0].ID, idem); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	saved := list(t, s, k, g.ID)
	if len(saved) != 1 {
		t.Fatalf("saved %d, want 1", len(saved))
	}
	fresh := 0
	for i, id := range ids {
		if id != saved[0] {
			t.Errorf("copy %d got %q, want %q", i, id, saved[0])
		}
		if !replays[i] {
			fresh++
		}
	}
	if fresh != 1 {
		t.Errorf("%d copies were saved as new, want 1", fresh)
	}
}

// A key sent again with a different request is refused, and what was saved
// under it stays as it was.
func keyReusedForADifferentRequest(t *testing.T, s store.Store, k kind) {
	ctx := t.Context()
	g := newGroup(t, s, "Jay", "Ali")
	jay := g.Members[0].ID

	first, _, err := k.add(ctx, s, g, jay, store.Idempotency{Key: "k1", Fingerprint: "f1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := k.add(ctx, s, g, jay, store.Idempotency{Key: "k1", Fingerprint: "something else"}); !errors.Is(err, store.ErrKeyReused) {
		t.Errorf("the same key with a different request: %v, want ErrKeyReused", err)
	}
	again, replayed, err := k.add(ctx, s, g, jay, store.Idempotency{Key: "k1", Fingerprint: "f1"})
	if err != nil || !replayed || again != first {
		t.Errorf("the first request again: got %q, replayed %v, err %v; want %q replayed", again, replayed, err, first)
	}
	if saved := list(t, s, k, g.ID); len(saved) != 1 {
		t.Errorf("saved %d, want 1", len(saved))
	}
}

// Without a key every request is new, even an identical one: two taxi
// rides can cost the same. A store that keeps a missing key as "" under a
// unique index would wrongly refuse the second.
func noKeyMeansEveryRequestIsNew(t *testing.T, s store.Store, k kind) {
	ctx := t.Context()
	g := newGroup(t, s, "Jay", "Ali")
	for i := range 2 {
		if _, replayed, err := k.add(ctx, s, g, g.Members[0].ID, store.Idempotency{}); err != nil || replayed {
			t.Errorf("request %d: replayed %v, err %v; want it saved", i+1, replayed, err)
		}
	}
	if saved := list(t, s, k, g.ID); len(saved) != 2 {
		t.Errorf("saved %d, want 2", len(saved))
	}
}

// A refused request doesn't use up its key, so the client can correct the
// request and send it again under the same one.
func refusedRequestLeavesItsKeyUnused(t *testing.T, s store.Store, k kind) {
	ctx := t.Context()
	g := newGroup(t, s, "Jay", "Ali")
	outsider := newGroup(t, s, "Mei").Members[0].ID

	if _, _, err := k.add(ctx, s, g, outsider, store.Idempotency{Key: "k1", Fingerprint: "f1"}); !errors.Is(err, store.ErrNotMember) {
		t.Fatalf("paid for by someone from another group: %v, want ErrNotMember", err)
	}
	if _, replayed, err := k.add(ctx, s, g, g.Members[0].ID, store.Idempotency{Key: "k1", Fingerprint: "f2"}); err != nil || replayed {
		t.Errorf("the corrected request under the same key: replayed %v, err %v; want it saved", replayed, err)
	}
}

// A deleted record keeps its key. The request that saved it, sent again
// late, as by a phone that lost its connection, gets back what it saved
// and doesn't save it again. A different request under the key is still
// refused.
func deletedRecordKeepsItsKey(t *testing.T, s store.Store, k kind) {
	ctx := t.Context()
	g := newGroup(t, s, "Jay", "Ali")
	jay := g.Members[0].ID
	idem := store.Idempotency{Key: "k1", Fingerprint: "f1"}

	id, _, err := k.add(ctx, s, g, jay, idem)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.remove(ctx, s, g.ID, id); err != nil {
		t.Fatalf("deleting: %v", err)
	}
	again, replayed, err := k.add(ctx, s, g, jay, idem)
	if err != nil || !replayed || again != id {
		t.Errorf("the request again after the delete: got %q, replayed %v, err %v; want %q replayed", again, replayed, err, id)
	}
	if _, _, err := k.add(ctx, s, g, jay, store.Idempotency{Key: "k1", Fingerprint: "f2"}); !errors.Is(err, store.ErrKeyReused) {
		t.Errorf("a different request under the key: %v, want ErrKeyReused", err)
	}
	if saved := list(t, s, k, g.ID); len(saved) != 0 {
		t.Errorf("%d listed after the delete, want none", len(saved))
	}
}

// newGroup makes a group of these people, or fails the test.
func newGroup(t *testing.T, s store.Store, people ...string) store.Group {
	t.Helper()
	g, err := s.CreateGroup(t.Context(), "House", people)
	if err != nil {
		t.Fatalf("making a group: %v", err)
	}
	return g
}

// members gives the people in a group, or fails the test.
func members(t *testing.T, s store.Store, groupID string) []store.Member {
	t.Helper()
	g, err := s.Group(t.Context(), groupID)
	if err != nil {
		t.Fatal(err)
	}
	return g.Members
}

// list gives the IDs of a group's records of kind k, or fails the test.
func list(t *testing.T, s store.Store, k kind, groupID string) []string {
	t.Helper()
	ids, err := k.list(t.Context(), s, groupID)
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

// people gives n different names.
func people(n int) []string {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("Person %d", i+1)
	}
	return names
}

// expense is RM10 from each of sharedBy, paid for by paidBy.
func expense(paidBy string, sharedBy ...string) store.Expense {
	e := store.Expense{Description: "Groceries", PaidBy: paidBy, SpentOn: "2026-12-01"}
	for _, m := range sharedBy {
		e.Shares = append(e.Shares, ledger.Share{Member: m, Amount: 1000})
		e.Amount += 1000
	}
	return e
}

// payment is RM50 from one person to another.
func payment(from, to string) store.Payment {
	return store.Payment{From: from, To: to, Amount: 5000, PaidOn: "2026-12-02"}
}

// checkCreatedAt fails the test unless at is set, and in UTC.
func checkCreatedAt(t *testing.T, what string, at time.Time) {
	t.Helper()
	if at.IsZero() || at.Location() != time.UTC {
		t.Errorf("%s: createdAt is %v, want a time in UTC", what, at)
	}
}

// sameExpense reports whether a and b hold the same values. CreatedAt is
// compared as an instant: a store may read a time back in another form.
func sameExpense(a, b store.Expense) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return false
	}
	a.CreatedAt, b.CreatedAt = time.Time{}, time.Time{}
	return reflect.DeepEqual(a, b)
}

// samePayment is sameExpense for payments.
func samePayment(a, b store.Payment) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return false
	}
	a.CreatedAt, b.CreatedAt = time.Time{}, time.Time{}
	return a == b
}
