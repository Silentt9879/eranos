package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-sql-driver/mysql"

	"github.com/Silentt9879/eranos/internal/ledger"
)

// MySQL is a Store that keeps everything in MySQL 8.0 or later.
//
// The database, not a lock in Go, keeps things right when requests arrive
// at once, so several servers can share one database. Unique indexes keep
// names and idempotency keys unique, locking a group's row while someone
// joins keeps it to MaxMembers people, and locking an expense's row while
// it is changed makes changes to it one after another.
type MySQL struct {
	db  *sql.DB
	now func() time.Time
}

var _ Store = (*MySQL)(nil)

// The MySQL errors the store acts on. errors.Is matches them by number.
var (
	errDuplicate = &mysql.MySQLError{Number: 1062} // ER_DUP_ENTRY: a unique index refused a row
	errDeadlock  = &mysql.MySQLError{Number: 1213} // ER_LOCK_DEADLOCK: MySQL rolled a transaction back
)

// errRaced means a unique index refused an expense or a payment because
// another copy of the same request saved it first.
var errRaced = errors.New("another copy of this request was saved first")

// OpenMySQL connects to the database that dsn names, brings its tables up
// to date, and returns a store that keeps its data there. dsn is in the
// driver's form, such as "eranos:secret@tcp(127.0.0.1:3306)/eranos". Close
// the store when done with it.
func OpenMySQL(ctx context.Context, dsn string) (*MySQL, error) {
	cfg, err := mysqlConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("%w (a DSN looks like user:password@tcp(host:3306)/database)", err)
	}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(connector)
	// MySQL drops connections left idle past its wait_timeout: retire them
	// well before that.
	db.SetConnMaxLifetime(3 * time.Minute)
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(20)

	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("connecting to MySQL: %w", err)
	}
	if err := migrate(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("bringing the tables up to date: %w", err)
	}
	return &MySQL{db: db, now: time.Now}, nil
}

// mysqlConfig reads dsn, and sets what the store relies on whatever dsn
// says: dates and times read back as time.Time, in UTC.
func mysqlConfig(dsn string) (*mysql.Config, error) {
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		return nil, err
	}
	cfg.ParseTime = true
	cfg.Loc = time.UTC
	return cfg, nil
}

// Close closes the connections to the database.
func (s *MySQL) Close() error { return s.db.Close() }

// Stats gives the numbers of the pool of connections, for metrics.
func (s *MySQL) Stats() sql.DBStats { return s.db.Stats() }

func (s *MySQL) CreateGroup(ctx context.Context, name string, members []string) (Group, error) {
	if len(members) > MaxMembers {
		return Group{}, ErrGroupFull
	}
	var g Group
	err := s.write(ctx, func(tx *sql.Tx) error {
		g = Group{ID: newID(), Name: name, Members: []Member{}, CreatedAt: s.timestamp()}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO expense_groups (id, name, created_at) VALUES (?, ?, ?)`,
			g.ID, g.Name, g.CreatedAt); err != nil {
			return err
		}
		for _, n := range members {
			m := Member{ID: newID(), Name: n}
			if err := insertMember(ctx, tx, g.ID, m); err != nil {
				return err
			}
			g.Members = append(g.Members, m)
		}
		return nil
	})
	if err != nil {
		return Group{}, err
	}
	return g, nil
}

func (s *MySQL) Group(ctx context.Context, id string) (Group, error) {
	if !maybeID(id) {
		return Group{}, ErrNotFound
	}
	var g Group
	err := s.read(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx,
			`SELECT id, name, created_at FROM expense_groups WHERE id = ?`, id).
			Scan(&g.ID, &g.Name, &g.CreatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		g.Members, err = groupMembers(ctx, tx, id)
		return err
	})
	if err != nil {
		return Group{}, err
	}
	return g, nil
}

func (s *MySQL) AddMember(ctx context.Context, groupID, name string) (Member, error) {
	var m Member
	err := s.write(ctx, func(tx *sql.Tx) error {
		// With the group's row locked, people joining at once are counted
		// one after another.
		if err := lockGroup(ctx, tx, groupID); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM members WHERE group_id = ?`, groupID).Scan(&n); err != nil {
			return err
		}
		if n >= MaxMembers {
			return ErrGroupFull
		}
		m = Member{ID: newID(), Name: name}
		return insertMember(ctx, tx, groupID, m)
	})
	if err != nil {
		return Member{}, err
	}
	return m, nil
}

func (s *MySQL) AddExpense(ctx context.Context, groupID string, e Expense, idem Idempotency) (Expense, bool, error) {
	var saved Expense
	var replayed bool
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := groupExists(ctx, tx, groupID); err != nil {
			return err
		}
		var err error
		if saved, replayed, err = priorExpense(ctx, tx, groupID, idem); err != nil || replayed {
			return err
		}
		named := []string{e.PaidBy}
		for _, sh := range e.Shares {
			named = append(named, sh.Member)
		}
		if err := checkMembers(ctx, tx, groupID, named); err != nil {
			return err
		}

		saved = e
		saved.ID, saved.CreatedAt, saved.Version = newID(), s.timestamp(), 1
		saved.Shares = slices.Clone(e.Shares)
		key, fingerprint := idemColumns(idem)
		_, err = tx.ExecContext(ctx,
			`INSERT INTO expenses (id, group_id, description, amount, paid_by, spent_on, created_at, idem_key, idem_fingerprint)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			saved.ID, groupID, saved.Description, saved.Amount, saved.PaidBy, saved.SpentOn, saved.CreatedAt, key, fingerprint)
		if errors.Is(err, errDuplicate) {
			return errRaced
		}
		if err != nil {
			return err
		}
		return insertShares(ctx, tx, saved.ID, saved.Shares)
	})
	if errors.Is(err, errRaced) {
		saved, replayed, err = priorExpense(ctx, s.db, groupID, idem)
		if err == nil && !replayed {
			err = errors.New("an expense was refused as a repeat, but no earlier one is saved under its key")
		}
	}
	if err != nil {
		return Expense{}, false, err
	}
	return saved, replayed, nil
}

func (s *MySQL) Expenses(ctx context.Context, groupID string) ([]Expense, error) {
	var expenses []Expense
	err := s.read(ctx, func(tx *sql.Tx) error {
		if err := groupExists(ctx, tx, groupID); err != nil {
			return err
		}
		var err error
		expenses, _, err = expensesWhere(ctx, tx, "e.group_id = ? AND e.deleted_at IS NULL", groupID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return expenses, nil
}

func (s *MySQL) UpdateExpense(ctx context.Context, groupID, id string, version int64, e Expense) (Expense, error) {
	var saved Expense
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := lockExpense(ctx, tx, groupID, id, version); err != nil {
			return err
		}
		named := []string{e.PaidBy}
		for _, sh := range e.Shares {
			named = append(named, sh.Member)
		}
		if err := checkMembers(ctx, tx, groupID, named); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE expenses SET description = ?, amount = ?, paid_by = ?, spent_on = ?, version = version + 1 WHERE id = ?`,
			e.Description, e.Amount, e.PaidBy, e.SpentOn, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM expense_shares WHERE expense_id = ?`, id); err != nil {
			return err
		}
		if err := insertShares(ctx, tx, id, e.Shares); err != nil {
			return err
		}
		found, _, err := expensesWhere(ctx, tx, "e.id = ?", id)
		if err != nil {
			return err
		}
		saved = found[0]
		return nil
	})
	if err != nil {
		return Expense{}, err
	}
	return saved, nil
}

func (s *MySQL) DeleteExpense(ctx context.Context, groupID, id string, version int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := lockExpense(ctx, tx, groupID, id, version); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE expenses SET deleted_at = ? WHERE id = ?`, s.timestamp(), id)
		return err
	})
}

func (s *MySQL) AddPayment(ctx context.Context, groupID string, p Payment, idem Idempotency) (Payment, bool, error) {
	var saved Payment
	var replayed bool
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := groupExists(ctx, tx, groupID); err != nil {
			return err
		}
		var err error
		if saved, replayed, err = priorPayment(ctx, tx, groupID, idem); err != nil || replayed {
			return err
		}
		if err := checkMembers(ctx, tx, groupID, []string{p.From, p.To}); err != nil {
			return err
		}

		saved = p
		saved.ID, saved.CreatedAt = newID(), s.timestamp()
		key, fingerprint := idemColumns(idem)
		_, err = tx.ExecContext(ctx,
			`INSERT INTO payments (id, group_id, from_member, to_member, amount, paid_on, created_at, idem_key, idem_fingerprint)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			saved.ID, groupID, saved.From, saved.To, saved.Amount, saved.PaidOn, saved.CreatedAt, key, fingerprint)
		if errors.Is(err, errDuplicate) {
			return errRaced
		}
		return err
	})
	if errors.Is(err, errRaced) {
		saved, replayed, err = priorPayment(ctx, s.db, groupID, idem)
		if err == nil && !replayed {
			err = errors.New("a payment was refused as a repeat, but no earlier one is saved under its key")
		}
	}
	if err != nil {
		return Payment{}, false, err
	}
	return saved, replayed, nil
}

func (s *MySQL) Payments(ctx context.Context, groupID string) ([]Payment, error) {
	var payments []Payment
	err := s.read(ctx, func(tx *sql.Tx) error {
		if err := groupExists(ctx, tx, groupID); err != nil {
			return err
		}
		var err error
		payments, _, err = paymentsWhere(ctx, tx, "p.group_id = ? AND p.deleted_at IS NULL", groupID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return payments, nil
}

func (s *MySQL) DeletePayment(ctx context.Context, groupID, id string) error {
	if !maybeID(groupID) || !maybeID(id) {
		return ErrNotFound
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		// Of two deletes at once, the second waits for the first's lock on
		// the row, then finds it deleted, and changes nothing.
		res, err := tx.ExecContext(ctx,
			`UPDATE payments SET deleted_at = ? WHERE id = ? AND group_id = ? AND deleted_at IS NULL`,
			s.timestamp(), id, groupID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (s *MySQL) Subscribe(ctx context.Context, groupID, memberID string, sub Subscription) error {
	hash := endpointHash(sub.Endpoint)
	return s.write(ctx, func(tx *sql.Tx) error {
		// With the person's row locked, browsers subscribing at once are
		// counted one after another.
		if err := memberOf(ctx, tx, groupID, memberID, true); err != nil {
			return err
		}
		var seq int64
		err := tx.QueryRowContext(ctx, `SELECT seq FROM subscriptions WHERE member_id = ? AND endpoint_hash = ?`,
			memberID, hash).Scan(&seq)
		switch {
		case err == nil:
			_, err = tx.ExecContext(ctx, `UPDATE subscriptions SET p256dh = ?, auth = ? WHERE seq = ?`,
				sub.P256DH, sub.Auth, seq)
		case errors.Is(err, sql.ErrNoRows):
			_, err = tx.ExecContext(ctx, `INSERT INTO subscriptions
				(group_id, member_id, endpoint, endpoint_hash, p256dh, auth, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				groupID, memberID, sub.Endpoint, hash, sub.P256DH, sub.Auth, s.timestamp())
		}
		if err != nil {
			return err
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM subscriptions WHERE member_id = ?`, memberID).Scan(&n); err != nil {
			return err
		}
		if n > MaxSubscriptions {
			_, err = tx.ExecContext(ctx, `DELETE FROM subscriptions WHERE member_id = ? ORDER BY seq LIMIT ?`,
				memberID, n-MaxSubscriptions)
		}
		return err
	})
}

func (s *MySQL) Unsubscribe(ctx context.Context, groupID, memberID, endpoint string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := memberOf(ctx, tx, groupID, memberID, false); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM subscriptions WHERE member_id = ? AND endpoint_hash = ?`,
			memberID, endpointHash(endpoint))
		return err
	})
}

func (s *MySQL) Subscriptions(ctx context.Context, groupID, memberID string) ([]Subscription, error) {
	subs := []Subscription{}
	err := s.read(ctx, func(tx *sql.Tx) error {
		if err := memberOf(ctx, tx, groupID, memberID, false); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx,
			`SELECT endpoint, p256dh, auth FROM subscriptions WHERE member_id = ? ORDER BY seq`, memberID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var sub Subscription
			if err := rows.Scan(&sub.Endpoint, &sub.P256DH, &sub.Auth); err != nil {
				return err
			}
			subs = append(subs, sub)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return subs, nil
}

func (s *MySQL) ForgetEndpoint(ctx context.Context, endpoint string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM subscriptions WHERE endpoint_hash = ?`, endpointHash(endpoint))
	return err
}

func (s *MySQL) Subscribers(ctx context.Context, since time.Time) ([]Subscriber, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT m.group_id, m.id, m.reminded_at FROM members m
		WHERE EXISTS (SELECT 1 FROM subscriptions s WHERE s.member_id = m.id)
		AND (m.reminded_at IS NULL OR m.reminded_at < ?)`, since.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	due := []Subscriber{}
	for rows.Next() {
		var sub Subscriber
		var at sql.NullTime
		if err := rows.Scan(&sub.GroupID, &sub.MemberID, &at); err != nil {
			return nil, err
		}
		sub.RemindedAt = at.Time
		due = append(due, sub)
	}
	return due, rows.Err()
}

func (s *MySQL) ClaimReminder(ctx context.Context, groupID, memberID string, at, since time.Time) (bool, error) {
	if !maybeID(groupID) || !maybeID(memberID) {
		return false, nil
	}
	// The row's lock has claims made at once wait for each other, and each
	// checks reminded_at as the one before left it.
	res, err := s.db.ExecContext(ctx, `UPDATE members SET reminded_at = ?
		WHERE id = ? AND group_id = ? AND (reminded_at IS NULL OR reminded_at < ?)`,
		at.UTC().Truncate(time.Microsecond), memberID, groupID, since.UTC())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *MySQL) ReleaseReminder(ctx context.Context, groupID, memberID string, at time.Time) error {
	if !maybeID(groupID) || !maybeID(memberID) {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `UPDATE members SET reminded_at = NULL
		WHERE id = ? AND group_id = ? AND reminded_at = ?`, memberID, groupID, at.UTC().Truncate(time.Microsecond))
	return err
}

func (s *MySQL) Key(ctx context.Context, name string, newValue func() ([]byte, error)) ([]byte, error) {
	var v []byte
	err := s.db.QueryRowContext(ctx, `SELECT value FROM server_keys WHERE name = ?`, name).Scan(&v)
	if !errors.Is(err, sql.ErrNoRows) {
		return v, err
	}
	made, err := newValue()
	if err != nil {
		return nil, err
	}
	// Of servers making one at once, the first to insert it wins, and the
	// rest read what it made.
	_, err = s.db.ExecContext(ctx, `INSERT INTO server_keys (name, value, created_at) VALUES (?, ?, ?)`,
		name, made, s.timestamp())
	if err != nil && !errors.Is(err, errDuplicate) {
		return nil, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT value FROM server_keys WHERE name = ?`, name).Scan(&v)
	return v, err
}

// memberOf returns ErrNotFound for an unknown group, and ErrNotMember for
// someone not in it. With lock, it locks the person's row until tx ends.
func memberOf(ctx context.Context, tx *sql.Tx, groupID, memberID string, lock bool) error {
	if err := groupExists(ctx, tx, groupID); err != nil {
		return err
	}
	if !maybeID(memberID) {
		return ErrNotMember
	}
	query := `SELECT 1 FROM members WHERE id = ? AND group_id = ?`
	if lock {
		query += ` FOR UPDATE`
	}
	var found int
	err := tx.QueryRowContext(ctx, query, memberID, groupID).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotMember
	}
	return err
}

func endpointHash(endpoint string) []byte {
	h := sha256.Sum256([]byte(endpoint))
	return h[:]
}

// timestamp is the time now, cut to the microsecond that DATETIME(6)
// keeps, so that what an Add returns is what later reads give back.
func (s *MySQL) timestamp() time.Time {
	return s.now().UTC().Truncate(time.Microsecond)
}

// write runs fn in a transaction, and runs it again, up to three times in
// all, if MySQL rolls it back to break a deadlock. The transaction is READ
// COMMITTED: each query sees what others have committed by then, so a
// check made after waiting for a lock sees what changed during the wait.
func (s *MySQL) write(ctx context.Context, fn func(*sql.Tx) error) error {
	for attempt := 1; ; attempt++ {
		err := s.inTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, fn)
		if !errors.Is(err, errDeadlock) || attempt == 3 {
			return err
		}
	}
}

// read runs fn in a read-only transaction. It is REPEATABLE READ, so all
// of fn's queries see the data as it was at one moment.
func (s *MySQL) read(ctx context.Context, fn func(*sql.Tx) error) error {
	return s.inTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, fn)
}

func (s *MySQL) inTx(ctx context.Context, opts *sql.TxOptions, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// querier is what a *sql.DB and a *sql.Tx have in common.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// maybeID reports whether id could be one of the store's IDs. They are
// ASCII, so text that isn't valid UTF-8, as from a mangled link, is turned
// away here rather than sent to MySQL as text.
func maybeID(id string) bool { return utf8.ValidString(id) }

// groupExists returns ErrNotFound unless there is a group with this ID.
func groupExists(ctx context.Context, q querier, id string) error {
	return findGroup(ctx, q, `SELECT 1 FROM expense_groups WHERE id = ?`, id)
}

// lockGroup is groupExists, and also locks the group's row until tx ends.
func lockGroup(ctx context.Context, tx *sql.Tx, id string) error {
	return findGroup(ctx, tx, `SELECT 1 FROM expense_groups WHERE id = ? FOR UPDATE`, id)
}

func findGroup(ctx context.Context, q querier, query, id string) error {
	if !maybeID(id) {
		return ErrNotFound
	}
	var found int
	err := q.QueryRowContext(ctx, query, id).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// insertMember adds m to a group, or returns ErrNameTaken if someone there
// has that name already, ignoring case.
func insertMember(ctx context.Context, tx *sql.Tx, groupID string, m Member) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO members (id, group_id, name) VALUES (?, ?, ?)`, m.ID, groupID, m.Name)
	// Of the table's two unique indexes, only the one on the group and the
	// name can refuse the row: IDs are 128 random bits.
	if errors.Is(err, errDuplicate) {
		return ErrNameTaken
	}
	return err
}

// lockExpense locks an expense's row until tx ends, so that changes to it
// are made one after another. It returns ErrNotFound unless the group has
// such an expense, not deleted, and ErrConflict unless it is at version.
func lockExpense(ctx context.Context, tx *sql.Tx, groupID, id string, version int64) error {
	if !maybeID(groupID) || !maybeID(id) {
		return ErrNotFound
	}
	var current int64
	err := tx.QueryRowContext(ctx,
		`SELECT version FROM expenses WHERE id = ? AND group_id = ? AND deleted_at IS NULL FOR UPDATE`,
		id, groupID).Scan(&current)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrNotFound
	case err != nil:
		return err
	case current != version:
		return ErrConflict
	}
	return nil
}

// insertShares saves who shares an expense, in the order given.
func insertShares(ctx context.Context, tx *sql.Tx, expenseID string, shares []ledger.Share) error {
	for i, sh := range shares {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO expense_shares (expense_id, ordinal, member_id, amount) VALUES (?, ?, ?, ?)`,
			expenseID, i, sh.Member, sh.Amount); err != nil {
			return err
		}
	}
	return nil
}

// groupMembers gives the people in a group, in the order they joined.
func groupMembers(ctx context.Context, q querier, groupID string) ([]Member, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, name FROM members WHERE group_id = ? ORDER BY seq`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	members := []Member{}
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.ID, &m.Name); err != nil {
			return nil, err
		}
		members = append(members, m)
	}
	return members, rows.Err()
}

// checkMembers returns ErrNotMember unless everyone in ids is in the group.
// People never leave a group, so what it checks stays true.
func checkMembers(ctx context.Context, q querier, groupID string, ids []string) error {
	members, err := groupMembers(ctx, q, groupID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if !slices.ContainsFunc(members, func(m Member) bool { return m.ID == id }) {
			return ErrNotMember
		}
	}
	return nil
}

// idemColumns gives the values for idem_key and idem_fingerprint: both
// NULL for a request without a key, so the unique index lets it through.
func idemColumns(idem Idempotency) (key, fingerprint any) {
	if idem.Key == "" {
		return nil, nil
	}
	return idem.Key, idem.Fingerprint
}

// priorExpense finds the expense saved earlier under idem.Key, if there is
// one. If the key came with a different request, it returns ErrKeyReused.
func priorExpense(ctx context.Context, q querier, groupID string, idem Idempotency) (Expense, bool, error) {
	if idem.Key == "" {
		return Expense{}, false, nil
	}
	found, fingerprints, err := expensesWhere(ctx, q, "e.group_id = ? AND e.idem_key = ?", groupID, idem.Key)
	return earlier(found, fingerprints, err, idem)
}

// priorPayment is priorExpense for payments.
func priorPayment(ctx context.Context, q querier, groupID string, idem Idempotency) (Payment, bool, error) {
	if idem.Key == "" {
		return Payment{}, false, nil
	}
	found, fingerprints, err := paymentsWhere(ctx, q, "p.group_id = ? AND p.idem_key = ?", groupID, idem.Key)
	return earlier(found, fingerprints, err, idem)
}

// earlier picks the record saved under idem.Key out of what a search for
// it found: nothing, or one record and the fingerprint it was saved with.
func earlier[T any](found []T, fingerprints []string, err error, idem Idempotency) (T, bool, error) {
	var none T
	if err != nil || len(found) == 0 {
		return none, false, err
	}
	if fingerprints[0] != idem.Fingerprint {
		return none, false, ErrKeyReused
	}
	return found[0], true, nil
}

// expensesWhere gives the expenses that match cond, oldest first, with
// their shares, and the fingerprint each was saved with. cond is a
// condition on the expenses table, as e. It is always a constant in this
// file, never built from a request.
func expensesWhere(ctx context.Context, q querier, cond string, args ...any) ([]Expense, []string, error) {
	expenses, fingerprints, err := expenseRows(ctx, q, cond, args)
	if err != nil || len(expenses) == 0 {
		return expenses, fingerprints, err
	}
	byID := make(map[string]int, len(expenses))
	for i, e := range expenses {
		byID[e.ID] = i
	}

	rows, err := q.QueryContext(ctx, `
		SELECT s.expense_id, s.member_id, s.amount
		FROM expense_shares s JOIN expenses e ON e.id = s.expense_id
		WHERE `+cond+`
		ORDER BY s.expense_id, s.ordinal`, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var sh ledger.Share
		if err := rows.Scan(&id, &sh.Member, &sh.Amount); err != nil {
			return nil, nil, err
		}
		// Outside a transaction, an expense saved between the two queries
		// can show up here only: it is left out.
		if i, ok := byID[id]; ok {
			expenses[i].Shares = append(expenses[i].Shares, sh)
		}
	}
	return expenses, fingerprints, rows.Err()
}

// expenseRows is expensesWhere without the shares.
func expenseRows(ctx context.Context, q querier, cond string, args []any) ([]Expense, []string, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT e.id, e.description, e.amount, e.paid_by, e.spent_on, e.created_at, e.version, COALESCE(e.idem_fingerprint, '')
		FROM expenses e
		WHERE `+cond+`
		ORDER BY e.seq`, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	expenses := []Expense{}
	var fingerprints []string
	for rows.Next() {
		var e Expense
		var spentOn time.Time
		var fingerprint string
		if err := rows.Scan(&e.ID, &e.Description, &e.Amount, &e.PaidBy, &spentOn, &e.CreatedAt, &e.Version, &fingerprint); err != nil {
			return nil, nil, err
		}
		e.SpentOn = spentOn.Format(time.DateOnly)
		expenses = append(expenses, e)
		fingerprints = append(fingerprints, fingerprint)
	}
	return expenses, fingerprints, rows.Err()
}

// paymentsWhere is expensesWhere for payments, with the table as p.
func paymentsWhere(ctx context.Context, q querier, cond string, args ...any) ([]Payment, []string, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT p.id, p.from_member, p.to_member, p.amount, p.paid_on, p.created_at, COALESCE(p.idem_fingerprint, '')
		FROM payments p
		WHERE `+cond+`
		ORDER BY p.seq`, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	payments := []Payment{}
	var fingerprints []string
	for rows.Next() {
		var p Payment
		var paidOn time.Time
		var fingerprint string
		if err := rows.Scan(&p.ID, &p.From, &p.To, &p.Amount, &paidOn, &p.CreatedAt, &fingerprint); err != nil {
			return nil, nil, err
		}
		p.PaidOn = paidOn.Format(time.DateOnly)
		payments = append(payments, p)
		fingerprints = append(fingerprints, fingerprint)
	}
	return payments, fingerprints, rows.Err()
}

// The changes to the tables, one statement per file.
//
//go:embed migrations/*.sql
var migrations embed.FS

// migrate brings the tables up to date. It runs, in name order, each file
// in migrations that hasn't run on this database yet, and records it in
// schema_migrations. Never change or rename a file once it has run
// anywhere: add another.
//
// Each file holds one statement because MySQL commits each change to a
// table as it is made: a file of several could stop halfway, and leave the
// tables between two versions. A named lock lets several servers start at
// once: one brings the tables up to date while the others wait.
func migrate(ctx context.Context, db *sql.DB) error {
	conn, err := db.Conn(ctx) // the lock belongs to one connection
	if err != nil {
		return err
	}
	defer conn.Close()
	var locked sql.NullInt64
	if err := conn.QueryRowContext(ctx, `SELECT GET_LOCK('eranos.migrate', 60)`).Scan(&locked); err != nil {
		return err
	}
	if locked.Int64 != 1 {
		return errors.New("another server was still bringing the tables up to date after a minute")
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), `DO RELEASE_LOCK('eranos.migrate')`)

	if _, err := conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		name       VARCHAR(100) NOT NULL PRIMARY KEY,
		applied_at DATETIME(6) NOT NULL
	)`); err != nil {
		return err
	}
	done, err := appliedMigrations(ctx, conn)
	if err != nil {
		return err
	}

	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	slices.Sort(files)
	for _, file := range files {
		name := path.Base(file)
		if done[name] {
			continue
		}
		b, err := migrations.ReadFile(file)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, statement(b)); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if _, err := conn.ExecContext(ctx,
			`INSERT INTO schema_migrations (name, applied_at) VALUES (?, ?)`,
			name, time.Now().UTC()); err != nil {
			return err
		}
	}
	return nil
}

// appliedMigrations gives the names of the files that have already run.
func appliedMigrations(ctx context.Context, conn *sql.Conn) (map[string]bool, error) {
	rows, err := conn.QueryContext(ctx, `SELECT name FROM schema_migrations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	done := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		done[name] = true
	}
	return done, rows.Err()
}

// statement is a migration file's one statement, without the semicolon
// that ends it: the driver sends one statement at a time.
func statement(file []byte) string {
	return strings.TrimSuffix(strings.TrimSpace(string(file)), ";")
}
