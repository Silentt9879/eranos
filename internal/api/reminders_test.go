package api

import (
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/Silentt9879/eranos/internal/live"
	"github.com/Silentt9879/eranos/internal/push"
	"github.com/Silentt9879/eranos/internal/store"
)

func newReminderClient(t *testing.T, reminders bool) (*client, store.Store) {
	st := store.NewMemory()
	h, err := New(st, live.NewHub(nil, nil), slog.New(slog.NewTextHandler(io.Discard, nil)), Options{Reminders: reminders})
	if err != nil {
		t.Fatal(err)
	}
	return &client{t, h}, st
}

// A browser's subscription, as PushSubscription.toJSON() writes it, with
// the key from RFC 8291's example.
const (
	endpoint     = "https://fcm.googleapis.com/fcm/send/dXJ2:APA91b"
	subscription = `{"endpoint":"` + endpoint + `","expirationTime":null,"keys":{` +
		`"p256dh":"BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4",` +
		`"auth":"BTBZMqHH6r4Tts7J_aSIgg"}}`
)

// Browsers get the key that reminders are signed with, which the store
// keeps, and can turn reminders on and off, for one person each.
func TestReminders(t *testing.T) {
	c, st := newReminderClient(t, true)
	var key struct{ Key string }
	if code := c.do("GET", "/api/push/key", "", nil, &key); code != 200 {
		t.Fatalf("key: %d", code)
	}
	raw, err := base64.RawURLEncoding.DecodeString(key.Key)
	if err != nil || len(raw) != 65 || raw[0] != 4 {
		t.Fatalf("the key %q isn't a P-256 public key: %v", key.Key, err)
	}
	// The worker signs with the same one, from the store.
	private, err := st.Key(t.Context(), "vapid", func() ([]byte, error) { return nil, errors.New("there should be one") })
	if err != nil {
		t.Fatal(err)
	}
	if kept, err := push.ParseKeys(private); err != nil || kept.Public() != key.Key {
		t.Errorf("the store keeps another key: %v", err)
	}
	var again struct{ Key string }
	if c.do("GET", "/api/push/key", "", nil, &again); again.Key != key.Key {
		t.Errorf("the key changed: %q", again.Key)
	}

	var g store.Group
	c.do("POST", "/api/groups", `{"name":"Sri Petaling house","members":["Ali","Mei"]}`, nil, &g)
	ali := g.Members[0].ID
	path := "/api/groups/" + g.ID + "/members/" + ali + "/reminders"
	want := []store.Subscription{{
		Endpoint: endpoint,
		P256DH:   "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4",
		Auth:     "BTBZMqHH6r4Tts7J_aSIgg",
	}}
	subscribed := func(want []store.Subscription) {
		t.Helper()
		got, err := st.Subscriptions(t.Context(), g.ID, ali)
		if err != nil || len(got) != len(want) || (len(want) > 0 && got[0] != want[0]) {
			t.Errorf("subscribed: %+v, %v; want %+v", got, err, want)
		}
	}
	for range 2 {
		if code := c.do("PUT", path, subscription, nil, nil); code != 204 {
			t.Fatalf("subscribe: %d", code)
		}
		subscribed(want)
	}
	// Keys come in one form, however the browser wrote them.
	padded := strings.Replace(subscription, `Aiw4"`, `Aiw4="`, 1)
	if padded == subscription {
		t.Fatal("nothing padded")
	}
	if code := c.do("PUT", path, padded, nil, nil); code != 204 {
		t.Fatalf("subscribe with padding: %d", code)
	}
	subscribed(want)

	if code := c.do("DELETE", path, `{"endpoint":"`+endpoint+`"}`, nil, nil); code != 204 {
		t.Fatalf("unsubscribe: %d", code)
	}
	subscribed(nil)
	if code := c.do("DELETE", path, `{"endpoint":"`+endpoint+`"}`, nil, nil); code != 204 {
		t.Errorf("unsubscribe again: %d", code)
	}
}

func TestBadSubscriptions(t *testing.T) {
	c, _ := newReminderClient(t, true)
	var g store.Group
	c.do("POST", "/api/groups", `{"name":"Sri Petaling house","members":["Ali","Mei"]}`, nil, &g)
	path := "/api/groups/" + g.ID + "/members/" + g.Members[0].ID + "/reminders"
	for _, r := range []struct {
		method, path, body string
		code               int
		says               string
	}{
		{"PUT", path, strings.Replace(subscription, "fcm.googleapis.com", "example.com", 1), 400, "isn't a push service"},
		{"PUT", path, strings.Replace(subscription, "https://", "http://", 1), 400, "https"},
		{"PUT", path, strings.Replace(subscription, "BCVx", "BCVy", 1), 400, "p256dh"},
		{"PUT", path, strings.Replace(subscription, "BTBZ", "BTB", 1), 400, "auth"},
		{"PUT", path, strings.Replace(subscription, "expirationTime", "expires", 1), 400, "unknown field"},
		{"PUT", path, `{}`, 400, "push endpoint"},
		{"PUT", "/api/groups/" + g.ID + "/members/nobody/reminders", subscription, 400, "isn't in the group"},
		{"PUT", "/api/groups/nowhere/members/" + g.Members[0].ID + "/reminders", subscription, 404, "not found"},
		{"DELETE", path, `{}`, 400, "endpoint"},
		{"DELETE", "/api/groups/" + g.ID + "/members/nobody/reminders", `{"endpoint":"` + endpoint + `"}`, 400, "isn't in the group"},
	} {
		var e errorBody
		if code := c.do(r.method, r.path, r.body, nil, &e); code != r.code || !strings.Contains(e.Error, r.says) {
			t.Errorf("%s %s %s: %d %q", r.method, r.path, r.body, code, e.Error)
		}
	}
}

// Without a worker to send them, reminders aren't offered.
func TestNoReminders(t *testing.T) {
	c, _ := newReminderClient(t, false)
	var g store.Group
	c.do("POST", "/api/groups", `{"name":"Sri Petaling house","members":["Ali","Mei"]}`, nil, &g)
	path := "/api/groups/" + g.ID + "/members/" + g.Members[0].ID + "/reminders"
	for _, r := range []struct{ method, path, body string }{
		{"GET", "/api/push/key", ""},
		{"PUT", path, subscription},
		{"DELETE", path, `{"endpoint":"` + endpoint + `"}`},
	} {
		var e errorBody
		if code := c.do(r.method, r.path, r.body, nil, &e); code != 404 || e.Error != errNoReminders.Error() {
			t.Errorf("%s %s: %d %q", r.method, r.path, code, e.Error)
		}
	}
}
