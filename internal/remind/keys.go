package remind

import (
	"context"

	"github.com/Silentt9879/eranos/internal/push"
	"github.com/Silentt9879/eranos/internal/store"
)

// Keys gives the key pair that reminders are signed with, making it the
// first time it's asked for. Browsers subscribe with its public half, and
// their push services refuse messages not signed with its private half, so
// every server and worker must use the same one: the store keeps it.
func Keys(ctx context.Context, s store.Store) (push.Keys, error) {
	private, err := s.Key(ctx, "vapid", func() ([]byte, error) {
		k, err := push.NewKeys()
		if err != nil {
			return nil, err
		}
		return k.Private(), nil
	})
	if err != nil {
		return push.Keys{}, err
	}
	return push.ParseKeys(private)
}
