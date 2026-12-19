package live

import (
	"context"
	"errors"

	"github.com/redis/go-redis/v9"
)

// Redis is a Bus that carries news between servers on one Redis channel,
// with pub/sub. Every server hears every group's news, and passes on what
// its own browsers watch. That's simple, and plenty until a server watches
// thousands of groups, when a channel for each group would do better.
//
// Redis keeps no pub/sub news for anyone who isn't listening. So while the
// connection is broken, news is lost: when it's back, the servers tell
// all their browsers to read their groups again.
type Redis struct {
	client  *redis.Client
	channel string
	sub     *redis.PubSub
	news    <-chan any
}

var _ Bus = (*Redis)(nil)

// NewRedis subscribes to channel, and returns once Redis has said the
// subscription has started, so this server hears all news published after
// that. It gives up when ctx ends.
func NewRedis(ctx context.Context, client *redis.Client, channel string) (*Redis, error) {
	sub := client.Subscribe(ctx, channel)
	// Each time the connection is made again, Redis says so with a
	// *redis.Subscription. Until then, go-redis pings Redis every 3 seconds
	// that nothing arrives, and makes the connection again if it gets no
	// answer: a connection that died quietly is found.
	news := sub.ChannelWithSubscriptions()
	for {
		select {
		case m, ok := <-news:
			if !ok {
				return nil, errors.New("the Redis subscription closed before it started")
			}
			if s, ok := m.(*redis.Subscription); ok && s.Kind == "subscribe" {
				return &Redis{client: client, channel: channel, sub: sub, news: news}, nil
			}
		case <-ctx.Done():
			sub.Close()
			return nil, ctx.Err()
		}
	}
}

func (r *Redis) Publish(ctx context.Context, group string) error {
	return r.client.Publish(ctx, r.channel, group).Err()
}

// Listen passes on news until ctx ends, then ends the subscription.
func (r *Redis) Listen(ctx context.Context, changed func(group string), missed func()) error {
	defer r.sub.Close()
	for {
		select {
		case m, ok := <-r.news:
			if !ok {
				return errors.New("the Redis subscription closed")
			}
			switch m := m.(type) {
			case *redis.Message:
				changed(m.Payload)
			case *redis.Subscription:
				// Subscribed again after the connection broke.
				if m.Kind == "subscribe" {
					missed()
				}
			}
		case <-ctx.Done():
			return nil
		}
	}
}
