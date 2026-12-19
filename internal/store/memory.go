package store

import (
	"context"
	"crypto/rand"
	"slices"
	"strings"
	"sync"
	"time"
)

// Memory is a Store that keeps everything in memory, behind one lock. It
// is for tests and for trying the API; everything is gone on restart.
type Memory struct {
	mu     sync.Mutex
	groups map[string]*memGroup
	now    func() time.Time
}

var _ Store = (*Memory)(nil)

type memGroup struct {
	Group
	// Deleted records stay, marked, so that their keys stay used.
	expenses []memExpense
	payments []memPayment
	// Requests already answered, by kind and Idempotency-Key.
	done map[string]prior
}

type memExpense struct {
	Expense
	deleted bool
}

type memPayment struct {
	Payment
	deleted bool
}

type prior struct {
	fingerprint string
	index       int // in expenses or payments
}

// NewMemory returns an empty Memory store.
func NewMemory() *Memory {
	return &Memory{groups: map[string]*memGroup{}, now: time.Now}
}

// newID returns 128 random bits as 26 letters and digits: impossible to
// guess, so a group's ID can be the secret in its link.
func newID() string { return rand.Text() }

func (m *Memory) CreateGroup(_ context.Context, name string, members []string) (Group, error) {
	if len(members) > MaxMembers {
		return Group{}, ErrGroupFull
	}
	g := &memGroup{
		Group: Group{ID: newID(), Name: name, Members: []Member{}, CreatedAt: m.now().UTC()},
		done:  map[string]prior{},
	}
	for _, n := range members {
		if g.hasName(n) {
			return Group{}, ErrNameTaken
		}
		g.Members = append(g.Members, Member{ID: newID(), Name: n})
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.groups[g.ID] = g
	return g.copy(), nil
}

func (m *Memory) Group(_ context.Context, id string) (Group, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.groups[id]
	if !ok {
		return Group{}, ErrNotFound
	}
	return g.copy(), nil
}

func (m *Memory) AddMember(_ context.Context, groupID, name string) (Member, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.groups[groupID]
	switch {
	case !ok:
		return Member{}, ErrNotFound
	case len(g.Members) >= MaxMembers:
		return Member{}, ErrGroupFull
	case g.hasName(name):
		return Member{}, ErrNameTaken
	}
	mem := Member{ID: newID(), Name: name}
	g.Members = append(g.Members, mem)
	return mem, nil
}

func (m *Memory) AddExpense(_ context.Context, groupID string, e Expense, idem Idempotency) (Expense, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.groups[groupID]
	if !ok {
		return Expense{}, false, ErrNotFound
	}
	if i, replay, err := g.answered("expense", idem); replay || err != nil {
		if err != nil {
			return Expense{}, false, err
		}
		return copyExpense(g.expenses[i].Expense), true, nil
	}
	if !g.membersOf(e) {
		return Expense{}, false, ErrNotMember
	}
	e.ID, e.CreatedAt, e.Version = newID(), m.now().UTC(), 1
	e.Shares = slices.Clone(e.Shares)
	g.expenses = append(g.expenses, memExpense{Expense: e})
	g.remember("expense", idem, len(g.expenses)-1)
	return copyExpense(e), false, nil
}

func (m *Memory) Expenses(_ context.Context, groupID string) ([]Expense, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.groups[groupID]
	if !ok {
		return nil, ErrNotFound
	}
	out := []Expense{}
	for _, e := range g.expenses {
		if !e.deleted {
			out = append(out, copyExpense(e.Expense))
		}
	}
	return out, nil
}

func (m *Memory) UpdateExpense(_ context.Context, groupID, id string, version int64, e Expense) (Expense, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, err := m.expenseAt(groupID, id, version)
	if err != nil {
		return Expense{}, err
	}
	if !m.groups[groupID].membersOf(e) {
		return Expense{}, ErrNotMember
	}
	current.Description, current.Amount, current.PaidBy, current.SpentOn = e.Description, e.Amount, e.PaidBy, e.SpentOn
	current.Shares = slices.Clone(e.Shares)
	current.Version++
	return copyExpense(current.Expense), nil
}

func (m *Memory) DeleteExpense(_ context.Context, groupID, id string, version int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.expenseAt(groupID, id, version)
	if err != nil {
		return err
	}
	e.deleted = true
	return nil
}

// expenseAt finds an expense to change, if it is still at version. The
// caller holds m.mu.
func (m *Memory) expenseAt(groupID, id string, version int64) (*memExpense, error) {
	g, ok := m.groups[groupID]
	if !ok {
		return nil, ErrNotFound
	}
	i := slices.IndexFunc(g.expenses, func(e memExpense) bool { return e.ID == id && !e.deleted })
	switch {
	case i < 0:
		return nil, ErrNotFound
	case g.expenses[i].Version != version:
		return nil, ErrConflict
	}
	return &g.expenses[i], nil
}

func (m *Memory) AddPayment(_ context.Context, groupID string, p Payment, idem Idempotency) (Payment, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.groups[groupID]
	if !ok {
		return Payment{}, false, ErrNotFound
	}
	if i, replay, err := g.answered("payment", idem); replay || err != nil {
		if err != nil {
			return Payment{}, false, err
		}
		return g.payments[i].Payment, true, nil
	}
	if !g.isMember(p.From) || !g.isMember(p.To) {
		return Payment{}, false, ErrNotMember
	}
	p.ID, p.CreatedAt = newID(), m.now().UTC()
	g.payments = append(g.payments, memPayment{Payment: p})
	g.remember("payment", idem, len(g.payments)-1)
	return p, false, nil
}

func (m *Memory) Payments(_ context.Context, groupID string) ([]Payment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.groups[groupID]
	if !ok {
		return nil, ErrNotFound
	}
	out := []Payment{}
	for _, p := range g.payments {
		if !p.deleted {
			out = append(out, p.Payment)
		}
	}
	return out, nil
}

func (m *Memory) DeletePayment(_ context.Context, groupID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.groups[groupID]
	if !ok {
		return ErrNotFound
	}
	i := slices.IndexFunc(g.payments, func(p memPayment) bool { return p.ID == id && !p.deleted })
	if i < 0 {
		return ErrNotFound
	}
	g.payments[i].deleted = true
	return nil
}

// answered looks up a request already answered under idem.Key: the index
// of what it saved, or ErrKeyReused if the key came with a different request.
func (g *memGroup) answered(kind string, idem Idempotency) (int, bool, error) {
	if idem.Key == "" {
		return 0, false, nil
	}
	a, ok := g.done[kind+" "+idem.Key]
	if !ok {
		return 0, false, nil
	}
	if a.fingerprint != idem.Fingerprint {
		return 0, false, ErrKeyReused
	}
	return a.index, true, nil
}

func (g *memGroup) remember(kind string, idem Idempotency, index int) {
	if idem.Key != "" {
		g.done[kind+" "+idem.Key] = prior{idem.Fingerprint, index}
	}
}

func (g *memGroup) isMember(id string) bool {
	return slices.ContainsFunc(g.Members, func(m Member) bool { return m.ID == id })
}

// membersOf reports whether who paid for e, and everyone sharing it, are in
// the group.
func (g *memGroup) membersOf(e Expense) bool {
	if !g.isMember(e.PaidBy) {
		return false
	}
	for _, s := range e.Shares {
		if !g.isMember(s.Member) {
			return false
		}
	}
	return true
}

// hasName reports whether someone in the group already has this name,
// ignoring case: two people both called "Ali" can't be told apart.
func (g *memGroup) hasName(name string) bool {
	return slices.ContainsFunc(g.Members, func(m Member) bool { return strings.EqualFold(m.Name, name) })
}

func (g *memGroup) copy() Group {
	c := g.Group
	c.Members = slices.Clone(g.Members)
	return c
}

func copyExpense(e Expense) Expense {
	e.Shares = slices.Clone(e.Shares)
	return e
}
