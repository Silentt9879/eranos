package api

import (
	"errors"
	"net/http"

	"github.com/Silentt9879/eranos/internal/push"
	"github.com/Silentt9879/eranos/internal/remind"
	"github.com/Silentt9879/eranos/internal/store"
)

// errNoReminders answers requests about reminders when no worker sends
// them.
var errNoReminders = errors.New("this server doesn't send reminders")

// pushKey gives the public key browsers subscribe with, so that only
// reminders signed with its private half reach them.
func (s *server) pushKey(_ http.ResponseWriter, r *http.Request) (int, any, error) {
	if !s.reminders {
		return 0, nil, errNoReminders
	}
	s.keyMu.Lock()
	defer s.keyMu.Unlock()
	if s.key == "" {
		keys, err := remind.Keys(r.Context(), s.store)
		if err != nil {
			return 0, nil, err
		}
		s.key = keys.Public()
	}
	return http.StatusOK, map[string]string{"key": s.key}, nil
}

// subscribe has a browser remind someone, with the subscription its push
// service gave it, as PushSubscription.toJSON() writes it. Sending it again
// is harmless, and updates the keys.
func (s *server) subscribe(w http.ResponseWriter, r *http.Request) (int, any, error) {
	if !s.reminders {
		return 0, nil, errNoReminders
	}
	var req struct {
		Endpoint       string   `json:"endpoint"`
		ExpirationTime *float64 `json:"expirationTime"` // which browsers don't set
		Keys           struct {
			P256DH string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
	}
	if _, err := decode(w, r, &req); err != nil {
		return 0, nil, err
	}
	sub, err := push.Subscription{Endpoint: req.Endpoint, P256DH: req.Keys.P256DH, Auth: req.Keys.Auth}.Checked(push.Hosts)
	if err != nil {
		return 0, nil, badRequest{err}
	}
	err = s.store.Subscribe(r.Context(), r.PathValue("group"), r.PathValue("member"),
		store.Subscription{Endpoint: sub.Endpoint, P256DH: sub.P256DH, Auth: sub.Auth})
	return http.StatusNoContent, nil, err
}

// unsubscribe stops a browser reminding someone. It's no error if it
// wasn't.
func (s *server) unsubscribe(w http.ResponseWriter, r *http.Request) (int, any, error) {
	if !s.reminders {
		return 0, nil, errNoReminders
	}
	var req struct {
		Endpoint string `json:"endpoint"`
	}
	if _, err := decode(w, r, &req); err != nil {
		return 0, nil, err
	}
	if req.Endpoint == "" {
		return 0, nil, invalid("say which browser: its endpoint")
	}
	err := s.store.Unsubscribe(r.Context(), r.PathValue("group"), r.PathValue("member"), req.Endpoint)
	return http.StatusNoContent, nil, err
}
