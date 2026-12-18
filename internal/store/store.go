// Package store keeps groups, their members, their expenses and the
// payments between them.
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Silentt9879/eranos/internal/ledger"
	"github.com/Silentt9879/eranos/internal/money"
)

// MaxMembers is the most people a group can have.
const MaxMembers = 50

// Group is a household, a trip or anyone else sharing costs. Its ID is
// also the secret in its link, so it is long and random.
type Group struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Members   []Member  `json:"members"`
	CreatedAt time.Time `json:"createdAt"`
}

// Member is a person in a group.
type Member struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Expense is something one member paid for, and how it is split.
type Expense struct {
	ID          string         `json:"id"`
	Description string         `json:"description"`
	Amount      money.Sen      `json:"amount"`
	PaidBy      string         `json:"paidBy"`
	SpentOn     string         `json:"spentOn"` // YYYY-MM-DD
	Shares      []ledger.Share `json:"shares"`
	CreatedAt   time.Time      `json:"createdAt"`
}

// Payment is money one member paid another to settle up.
type Payment struct {
	ID        string    `json:"id"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Amount    money.Sen `json:"amount"`
	PaidOn    string    `json:"paidOn"` // YYYY-MM-DD
	CreatedAt time.Time `json:"createdAt"`
}

// Idempotency makes a request safe to send twice: after a double tap, or a
// retry when the connection dropped before the answer came back. Key is
// chosen by the client, one per action. Fingerprint is a hash of the
// request, so a key reused for a different request is caught rather than
// answered with the wrong record.
type Idempotency struct {
	Key         string
	Fingerprint string
}

var (
	ErrNotFound  = errors.New("not found")
	ErrNameTaken = errors.New("someone in the group already has that name")
	ErrNotMember = errors.New("that person isn't in the group")
	ErrGroupFull = fmt.Errorf("a group can have at most %d people", MaxMembers)
	ErrKeyReused = errors.New("this Idempotency-Key was already used for a different request")
)

// Store keeps the data. Every method is safe to call from many goroutines
// at once.
type Store interface {
	// CreateGroup makes a group with these people in it.
	CreateGroup(ctx context.Context, name string, members []string) (Group, error)
	Group(ctx context.Context, id string) (Group, error)
	AddMember(ctx context.Context, groupID, name string) (Member, error)

	// AddExpense saves e, setting its ID and CreatedAt. If idem.Key was used
	// before for the same request, nothing new is saved: it returns the
	// expense saved then, with replayed set.
	AddExpense(ctx context.Context, groupID string, e Expense, idem Idempotency) (saved Expense, replayed bool, err error)
	Expenses(ctx context.Context, groupID string) ([]Expense, error)

	// AddPayment saves p, with the same idempotency rules as AddExpense.
	AddPayment(ctx context.Context, groupID string, p Payment, idem Idempotency) (saved Payment, replayed bool, err error)
	Payments(ctx context.Context, groupID string) ([]Payment, error)
}
