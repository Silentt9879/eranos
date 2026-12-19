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

// MaxSubscriptions is the most browsers that can remind one person.
// Subscribing another forgets the one subscribed longest ago.
const MaxSubscriptions = 10

// Subscription is a browser to remind someone on: a Web Push subscription,
// with the browser's keys in base64url.
type Subscription struct {
	Endpoint string `json:"endpoint"`
	P256DH   string `json:"p256dh"`
	Auth     string `json:"auth"`
}

// Subscriber is someone with at least one browser to remind them.
type Subscriber struct {
	GroupID    string
	MemberID   string
	RemindedAt time.Time // the zero time if never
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

	// Subscribe has the browser at sub.Endpoint remind someone in the
	// group, with sub's keys: subscribing it again changes them. It returns
	// ErrNotFound for an unknown group, and ErrNotMember for someone not in
	// it, as do Unsubscribe and Subscriptions.
	Subscribe(ctx context.Context, groupID, memberID string, sub Subscription) error
	// Unsubscribe stops the browser at endpoint reminding someone. It's no
	// error if it wasn't.
	Unsubscribe(ctx context.Context, groupID, memberID, endpoint string) error
	// Subscriptions gives the browsers that remind someone, subscribed
	// longest ago first.
	Subscriptions(ctx context.Context, groupID, memberID string) ([]Subscription, error)
	// ForgetEndpoint stops the browser at endpoint reminding anyone, in any
	// group, as when its push service says it's gone.
	ForgetEndpoint(ctx context.Context, endpoint string) error
	// Subscribers gives everyone with a browser to remind them, who hasn't
	// been reminded since since.
	Subscribers(ctx context.Context, since time.Time) ([]Subscriber, error)
	// ClaimReminder records that someone is reminded at at, unless they
	// have been since since, and reports whether it did. Of several workers
	// deciding at once, one claims the reminder.
	ClaimReminder(ctx context.Context, groupID, memberID string, at, since time.Time) (bool, error)
	// ReleaseReminder undoes the claim made at at, if it's still the last,
	// as when the reminder couldn't be sent on its way. The person is then
	// as if never reminded.
	ReleaseReminder(ctx context.Context, groupID, memberID string, at time.Time) error

	// Key gives the value kept under name. If there is none, it keeps and
	// gives the value newValue returns. Of several servers asking at once,
	// every one gets the same value.
	Key(ctx context.Context, name string, newValue func() ([]byte, error)) ([]byte, error)
}
