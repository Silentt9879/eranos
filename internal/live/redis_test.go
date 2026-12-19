package live

import (
	"crypto/rand"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// redisServers gives a client for each of two servers, sharing the Redis
// that ERANOS_TEST_REDIS_URL names, and a channel of their own. The test
// is skipped without it. In PowerShell, for example:
//
//	$env:ERANOS_TEST_REDIS_URL = "redis://127.0.0.1:6379/0"
func redisServers(t *testing.T) (one, two *redis.Client, channel string) {
	t.Helper()
	url := os.Getenv("ERANOS_TEST_REDIS_URL")
	if url == "" {
		t.Skip("set ERANOS_TEST_REDIS_URL to run this against Redis")
	}
	opt, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal("ERANOS_TEST_REDIS_URL isn't a Redis URL")
	}
	clients := make([]*redis.Client, 2)
	for i := range clients {
		o := *opt
		// A name to find the server's connections by.
		o.ClientName = "eranos-test-" + rand.Text()
		clients[i] = redis.NewClient(&o)
		t.Cleanup(func() { clients[i].Close() })
	}
	// Pub/sub channels are shared by every database in a Redis, and by any
	// server running beside the tests: use one of the test's own.
	return clients[0], clients[1], "eranos-test:" + rand.Text()
}

// hears waits up to d for w to hear news.
func hears(w *Watcher, d time.Duration) bool {
	select {
	case _, open := <-w.Changes:
		return open
	case <-time.After(d):
		return false
	}
}

func hubOn(t *testing.T, client *redis.Client, channel string) *Hub {
	t.Helper()
	bus, err := NewRedis(t.Context(), client, channel)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHub(bus, nil)
	go h.Run(t.Context())
	return h
}

// Through Redis, a change saved through one server reaches the browsers
// watching through another, and only those watching that group.
func TestRedisCarriesNewsBetweenServers(t *testing.T) {
	one, two, channel := redisServers(t)
	hubOne, hubTwo := hubOn(t, one, channel), hubOn(t, two, channel)
	onOne, onTwo, elsewhere := watch(t, hubOne, "A"), watch(t, hubTwo, "A"), watch(t, hubTwo, "B")

	if err := hubOne.Publish(t.Context(), "A"); err != nil {
		t.Fatal(err)
	}
	if !hears(onTwo, 5*time.Second) {
		t.Error("a watcher on the other server heard nothing")
	}
	if !hears(onOne, 5*time.Second) {
		t.Error("a watcher on the server that saved the change heard nothing")
	}
	if hears(elsewhere, 200*time.Millisecond) {
		t.Error("a watcher of another group heard of it")
	}
}

// When a server's connection to Redis breaks, go-redis makes it again, and
// the server tells all its watchers to read their groups again, since news
// may have been lost meanwhile. News then flows as before.
func TestRedisTellsWatchersAfterABreak(t *testing.T) {
	one, two, channel := redisServers(t)
	hubOne, hubTwo := hubOn(t, one, channel), hubOn(t, two, channel)
	w := watch(t, hubTwo, "A")

	// Cut server two's subscription, from Redis's side.
	name := two.Options().ClientName
	list, err := one.ClientList(t.Context()).Result()
	if err != nil {
		t.Fatal(err)
	}
	cut := 0
	for line := range strings.Lines(list) {
		if strings.Contains(line, " name="+name+" ") && strings.Contains(line, " sub=1 ") {
			id := strings.Fields(line)[0] // id=123
			if err := one.Do(t.Context(), "CLIENT", "KILL", "ID", strings.TrimPrefix(id, "id=")).Err(); err != nil {
				t.Fatal(err)
			}
			cut++
		}
	}
	if cut != 1 {
		t.Fatalf("found %d subscriptions of server two to cut, want 1", cut)
	}

	if !hears(w, 10*time.Second) {
		t.Fatal("after the break, the watcher wasn't told to read its group again")
	}
	if err := hubOne.Publish(t.Context(), "A"); err != nil {
		t.Fatal(err)
	}
	if !hears(w, 5*time.Second) {
		t.Error("after the break, news no longer reached the other server")
	}
}
