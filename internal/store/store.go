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
	// Version is 1 when the expense is added, and goes up by one each time
	// it is changed. A change names the version it was made to, so that a
	// change someone else made meanwhile isn't overwritten unseen.
	Version int64 `json:"version"`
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
	ErrConflict  = errors.New("the expense has changed since you read it")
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
	// Expenses gives the group's expenses, oldest first, without the ones
	// deleted.
	Expenses(ctx context.Context, groupID string) ([]Expense, error)

	// UpdateExpense replaces what an expense says with what e says: its
	// description, amount, who paid, the date and the shares. It returns
	// ErrConflict unless version is the expense's version now, and
	// ErrNotFound if there is no such expense in the group, or it was
	// deleted.
	UpdateExpense(ctx context.Context, groupID, id string, version int64, e Expense) (Expense, error)
	// DeleteExpense deletes an expense, with the same rules as
	// UpdateExpense. Its Idempotency-Key stays used: sending the request
	// that added it again gets back the expense as it was, and doesn't add
	// it again.
	DeleteExpense(ctx context.Context, groupID, id string, version int64) error

	// AddPayment saves p, with the same idempotency rules as AddExpense.
	AddPayment(ctx context.Context, groupID string, p Payment, idem Idempotency) (saved Payment, replayed bool, err error)
	// Payments gives the group's payments, oldest first, without the ones
	// deleted.
	Payments(ctx context.Context, groupID string) ([]Payment, error)
	// DeletePayment deletes a payment, or returns ErrNotFound if there is no
	// such payment in the group, or it was deleted. Payments are never
	// changed, so it needs no version. Its key stays used, as with
	// DeleteExpense.
	DeletePayment(ctx context.Context, groupID, id string) error
}
