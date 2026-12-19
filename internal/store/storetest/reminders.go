package storetest

import (
	"crypto/rand"
	"errors"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Silentt9879/eranos/internal/store"
)

// reminderTests are the tests of reminders and kept keys.
var reminderTests = []struct {
	name string
	run  func(t *testing.T, s store.Store)
}{
	{"SubscriptionsComeBackAsSaved", subscriptionsComeBackAsSaved},
	{"SubscriptionsNeedSomeoneInTheGroup", subscriptionsNeedSomeoneInTheGroup},
	{"UnsubscribingStopsOneBrowser", unsubscribingStopsOneBrowser},
	{"ForgottenEndpointsRemindNobody", forgottenEndpointsRemindNobody},
	{"SubscriptionsAreCapped", subscriptionsAreCapped},
	{"SubscribersAreThoseNotRemindedSince", subscribersAreThoseNotRemindedSince},
	{"RemindersAreClaimedOnce", remindersAreClaimedOnce},
	{"KeysAreKeptOnce", keysAreKeptOnce},
}

// newSubscription makes a browser's subscription, with an endpoint no other
// test uses.
func newSubscription() store.Subscription {
	id := rand.Text()
	return store.Subscription{
		Endpoint: "https://fcm.googleapis.com/fcm/send/" + id,
		P256DH:   "B" + id + id + id,
		Auth:     id[:22],
	}
}

func subscribe(t *testing.T, s store.Store, groupID, memberID string, sub store.Subscription) {
	t.Helper()
	if err := s.Subscribe(t.Context(), groupID, memberID, sub); err != nil {
		t.Fatalf("subscribing: %v", err)
	}
}

func subscriptions(t *testing.T, s store.Store, groupID, memberID string) []store.Subscription {
	t.Helper()
	subs, err := s.Subscriptions(t.Context(), groupID, memberID)
	if err != nil {
		t.Fatalf("subscriptions: %v", err)
	}
	if subs == nil {
		t.Fatal("subscriptions: nil, want an empty list")
	}
	return subs
}

func wantSubscriptions(t *testing.T, s store.Store, groupID, memberID string, want ...store.Subscription) {
	t.Helper()
	if want == nil {
		want = []store.Subscription{}
	}
	if got := subscriptions(t, s, groupID, memberID); !reflect.DeepEqual(got, want) {
		t.Errorf("subscriptions:\n got %+v\nwant %+v", got, want)
	}
}

func subscriptionsComeBackAsSaved(t *testing.T, s store.Store) {
	g := newGroup(t, s, "Jay", "Ali")
	jay, ali := g.Members[0].ID, g.Members[1].ID
	phone, laptop := newSubscription(), newSubscription()
	subscribe(t, s, g.ID, jay, phone)
	subscribe(t, s, g.ID, jay, laptop)
	wantSubscriptions(t, s, g.ID, jay, phone, laptop)
	wantSubscriptions(t, s, g.ID, ali)

	// The same browser again, with new keys: they change, in its place.
	again := newSubscription()
	again.Endpoint = phone.Endpoint
	subscribe(t, s, g.ID, jay, again)
	wantSubscriptions(t, s, g.ID, jay, again, laptop)
}

func subscriptionsNeedSomeoneInTheGroup(t *testing.T, s store.Store) {
	ctx := t.Context()
	g := newGroup(t, s, "Jay")
	jay := g.Members[0].ID
	mei := newGroup(t, s, "Mei").Members[0].ID
	sub := newSubscription()
	for _, c := range []struct {
		name            string
		groupID, member string
		want            error
	}{
		{"an unknown group", "NOSUCHGROUPNOSUCHGROUP0000", jay, store.ErrNotFound},
		{"a group ID that isn't UTF-8", "\xff\xfe", jay, store.ErrNotFound},
		{"someone in another group", g.ID, mei, store.ErrNotMember},
		{"someone unknown", g.ID, "NOSUCHMEMBERNOSUCHMEMBER00", store.ErrNotMember},
		{"a member ID that isn't UTF-8", g.ID, "\xff\xfe", store.ErrNotMember},
	} {
		if err := s.Subscribe(ctx, c.groupID, c.member, sub); !errors.Is(err, c.want) {
			t.Errorf("subscribing %s: %v, want %v", c.name, err, c.want)
		}
		if err := s.Unsubscribe(ctx, c.groupID, c.member, sub.Endpoint); !errors.Is(err, c.want) {
			t.Errorf("unsubscribing %s: %v, want %v", c.name, err, c.want)
		}
		if _, err := s.Subscriptions(ctx, c.groupID, c.member); !errors.Is(err, c.want) {
			t.Errorf("the subscriptions of %s: %v, want %v", c.name, err, c.want)
		}
	}
	wantSubscriptions(t, s, g.ID, jay)
}

// twoGroups is Jay and Ali in one group, and Jay again in another, with
// one phone reminding all three, and a laptop reminding Jay in the first.
func twoGroups(t *testing.T, s store.Store) (g, h store.Group, phone, laptop store.Subscription) {
	g, h = newGroup(t, s, "Jay", "Ali"), newGroup(t, s, "Jay")
	phone, laptop = newSubscription(), newSubscription()
	subscribe(t, s, g.ID, g.Members[0].ID, phone)
	subscribe(t, s, g.ID, g.Members[0].ID, laptop)
	subscribe(t, s, g.ID, g.Members[1].ID, phone)
	subscribe(t, s, h.ID, h.Members[0].ID, phone)
	return g, h, phone, laptop
}

func unsubscribingStopsOneBrowser(t *testing.T, s store.Store) {
	g, h, phone, laptop := twoGroups(t, s)
	jay, ali := g.Members[0].ID, g.Members[1].ID
	for range 2 {
		if err := s.Unsubscribe(t.Context(), g.ID, jay, phone.Endpoint); err != nil {
			t.Fatal(err)
		}
		wantSubscriptions(t, s, g.ID, jay, laptop)
		wantSubscriptions(t, s, g.ID, ali, phone)
		wantSubscriptions(t, s, h.ID, h.Members[0].ID, phone)
	}
}

func forgottenEndpointsRemindNobody(t *testing.T, s store.Store) {
	g, h, phone, laptop := twoGroups(t, s)
	for _, endpoint := range []string{phone.Endpoint, phone.Endpoint, newSubscription().Endpoint} {
		if err := s.ForgetEndpoint(t.Context(), endpoint); err != nil {
			t.Fatal(err)
		}
	}
	wantSubscriptions(t, s, g.ID, g.Members[0].ID, laptop)
	wantSubscriptions(t, s, g.ID, g.Members[1].ID)
	wantSubscriptions(t, s, h.ID, h.Members[0].ID)
}

func subscriptionsAreCapped(t *testing.T, s store.Store) {
	g := newGroup(t, s, "Jay", "Ali")
	jay, ali := g.Members[0].ID, g.Members[1].ID
	var subs []store.Subscription
	for range store.MaxSubscriptions + 2 {
		sub := newSubscription()
		subs = append(subs, sub)
		subscribe(t, s, g.ID, jay, sub)
	}
	wantSubscriptions(t, s, g.ID, jay, subs[2:]...)

	// Subscribing at once, still no more.
	var wg sync.WaitGroup
	for range 3 * store.MaxSubscriptions {
		wg.Go(func() {
			if err := s.Subscribe(t.Context(), g.ID, ali, newSubscription()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := len(subscriptions(t, s, g.ID, ali)); got != store.MaxSubscriptions {
		t.Errorf("after subscribing at once, %d subscriptions", got)
	}
}

// subscribersIn gives the subscribers in group g, by member.
func subscribersIn(t *testing.T, s store.Store, g store.Group, since time.Time) map[string]time.Time {
	t.Helper()
	all, err := s.Subscribers(t.Context(), since)
	if err != nil {
		t.Fatal(err)
	}
	mine := map[string]time.Time{}
	for _, sub := range all {
		if sub.GroupID != g.ID {
			continue
		}
		if _, twice := mine[sub.MemberID]; twice {
			t.Errorf("%s is listed twice", sub.MemberID)
		}
		mine[sub.MemberID] = sub.RemindedAt
	}
	return mine
}

func claim(t *testing.T, s store.Store, g store.Group, member string, at, since time.Time) bool {
	t.Helper()
	ok, err := s.ClaimReminder(t.Context(), g.ID, member, at, since)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func subscribersAreThoseNotRemindedSince(t *testing.T, s store.Store) {
	g := newGroup(t, s, "Jay", "Ali", "Mei")
	jay, ali := g.Members[0].ID, g.Members[1].ID
	subscribe(t, s, g.ID, jay, newSubscription())
	subscribe(t, s, g.ID, jay, newSubscription())
	subscribe(t, s, g.ID, ali, newSubscription())
	now := time.Now().UTC().Truncate(time.Microsecond)

	// Mei has no browser to remind her.
	if got, want := subscribersIn(t, s, g, now), map[string]time.Time{jay: {}, ali: {}}; !reflect.DeepEqual(got, want) {
		t.Errorf("never reminded: %v, want %v", got, want)
	}
	if !claim(t, s, g, jay, now, now.Add(-7*24*time.Hour)) {
		t.Fatal("couldn't claim a reminder for someone never reminded")
	}
	if got, want := subscribersIn(t, s, g, now), map[string]time.Time{ali: {}}; !reflect.DeepEqual(got, want) {
		t.Errorf("not reminded since then: %v, want %v", got, want)
	}
	got := subscribersIn(t, s, g, now.Add(time.Second))
	if len(got) != 2 || !got[jay].Equal(now) || !got[ali].IsZero() {
		t.Errorf("not reminded since a second later: %v, want Jay at %v", got, now)
	}
}

func remindersAreClaimedOnce(t *testing.T, s store.Store) {
	g := newGroup(t, s, "Jay")
	jay := g.Members[0].ID
	subscribe(t, s, g.ID, jay, newSubscription())
	week := 7 * 24 * time.Hour
	now := time.Now().UTC().Truncate(time.Microsecond)

	var claimed atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			ok, err := s.ClaimReminder(t.Context(), g.ID, jay, now, now.Add(-week))
			if err != nil {
				t.Error(err)
			}
			if ok {
				claimed.Add(1)
			}
		})
	}
	wg.Wait()
	if n := claimed.Load(); n != 1 {
		t.Fatalf("of 20 claims at once, %d won", n)
	}
	// A day later, the reminder is less than a week old.
	if claim(t, s, g, jay, now.Add(24*time.Hour), now.Add(24*time.Hour-week)) {
		t.Error("claimed again a day later")
	}
	later := now.Add(week + time.Second)
	if !claim(t, s, g, jay, later, later.Add(-week)) {
		t.Error("couldn't claim again a week later")
	}

	// Releasing an older claim leaves the last one.
	if err := s.ReleaseReminder(t.Context(), g.ID, jay, now); err != nil {
		t.Fatal(err)
	}
	if got := subscribersIn(t, s, g, later.Add(time.Second)); !got[jay].Equal(later) {
		t.Errorf("after releasing an older claim, reminded at %v, want %v", got[jay], later)
	}
	// Releasing the last: as if never reminded.
	if err := s.ReleaseReminder(t.Context(), g.ID, jay, later); err != nil {
		t.Fatal(err)
	}
	if got := subscribersIn(t, s, g, later); !got[jay].IsZero() || len(got) != 1 {
		t.Errorf("after releasing the claim: %v", got)
	}
	if !claim(t, s, g, jay, later, later.Add(-week)) {
		t.Error("couldn't claim after releasing")
	}

	// Nobody to claim for.
	other := newGroup(t, s, "Mei")
	if claim(t, s, other, jay, now, now.Add(-week)) || claim(t, s, g, "NOSUCHMEMBERNOSUCHMEMBER00", now, now.Add(-week)) {
		t.Error("claimed a reminder for someone not in the group")
	}
}

func keysAreKeptOnce(t *testing.T, s store.Store) {
	ctx := t.Context()
	name := "test-" + rand.Text()
	var made atomic.Int32
	newValue := func() ([]byte, error) {
		made.Add(1)
		return []byte(rand.Text()), nil
	}
	values := make([][]byte, 20)
	var wg sync.WaitGroup
	for i := range values {
		wg.Go(func() {
			v, err := s.Key(ctx, name, newValue)
			if err != nil {
				t.Error(err)
			}
			values[i] = v
		})
	}
	wg.Wait()
	for _, v := range values {
		if len(v) != 26 || !slices.Equal(v, values[0]) {
			t.Fatalf("asked at once, got %q and %q", values[0], v)
		}
	}
	before := made.Load()
	if v, err := s.Key(ctx, name, newValue); err != nil || !slices.Equal(v, values[0]) || made.Load() != before {
		t.Errorf("asked again: %q, %v, made another: %v", v, err, made.Load() != before)
	}
	if v, err := s.Key(ctx, name+"-other", newValue); err != nil || slices.Equal(v, values[0]) {
		t.Errorf("another name: %q, %v", v, err)
	}

	// If no value can be made, nothing is kept.
	failing := "test-" + rand.Text()
	boom := errors.New("no randomness")
	if _, err := s.Key(ctx, failing, func() ([]byte, error) { return nil, boom }); !errors.Is(err, boom) {
		t.Errorf("when the value can't be made: %v", err)
	}
	if v, err := s.Key(ctx, failing, newValue); err != nil || len(v) != 26 {
		t.Errorf("after that: %q, %v", v, err)
	}
}
