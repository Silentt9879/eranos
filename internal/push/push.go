// Package push sends Web Push messages to browsers, through the push
// service each browser uses: Google's for Chrome, Mozilla's for Firefox,
// Microsoft's for Edge, and Apple's for Safari.
//
// A message is encrypted for the one browser it's for (RFC 8291), so the
// push service carries it without reading it. It is signed with this
// server's key (VAPID, RFC 8292), the key the browser subscribed with, so
// that nobody else can send to that browser.
package push

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Subscription is where to send a browser's messages, and its keys, as its
// PushSubscription gives them: P256DH and Auth are in base64url.
type Subscription struct {
	Endpoint string
	P256DH   string
	Auth     string
}

// Keys is this server's VAPID key pair. A browser subscribes with the
// public key, and its push service then takes only messages signed with
// the private one.
type Keys struct {
	private *ecdsa.PrivateKey
}

// NewKeys makes a new key pair.
func NewKeys() (Keys, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Keys{}, err
	}
	return Keys{k}, nil
}

// ParseKeys reads a key pair from its private key, as Private gives it.
func ParseKeys(private []byte) (Keys, error) {
	k, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), private)
	if err != nil {
		return Keys{}, fmt.Errorf("not a push key: %w", err)
	}
	return Keys{k}, nil
}

// Private is the private key, to keep: 32 bytes.
func (k Keys) Private() []byte {
	b, err := k.private.Bytes()
	if err != nil {
		panic(err) // a P-256 key always has bytes
	}
	return b
}

// Public is the public key, in base64url, as a browser subscribes with it.
func (k Keys) Public() string {
	b, err := k.private.PublicKey.Bytes()
	if err != nil {
		panic(err)
	}
	return b64.EncodeToString(b)
}

var b64 = base64.RawURLEncoding

// Hosts are the push services that messages may go to, with the hosts under
// them: those of Chrome, Firefox, Edge and Safari. A browser names its own
// endpoint, and anyone with a group's link can say what it is. Sending only
// to these keeps a made-up endpoint from aiming the server's requests at
// anything else, such as a service on its own network.
var Hosts = []string{"fcm.googleapis.com", "push.services.mozilla.com", "notify.windows.com", "push.apple.com"}

// CheckEndpoint returns an error unless endpoint is an https URL on one of
// hosts, or a host under one, on the usual port. A host given with a port,
// as in tests, must match exactly.
func CheckEndpoint(endpoint string, hosts []string) error {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" {
		return errors.New("a push endpoint must be an https URL")
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	for _, h := range hosts {
		if strings.Contains(h, ":") {
			if strings.ToLower(u.Host) == h {
				return nil
			}
		} else if (port == "" || port == "443") && (host == h || strings.HasSuffix(host, "."+h)) {
			return nil
		}
	}
	return errors.New("that isn't a push service Eranos sends to")
}

// MaxEndpoint is the longest endpoint taken.
const MaxEndpoint = 2048

// Checked returns sub, with its keys in base64url without padding, or an
// error unless it could be a browser's subscription: its endpoint on one
// of hosts, as CheckEndpoint says, its key a public key on P-256, and its
// secret 16 bytes.
func (sub Subscription) Checked(hosts []string) (Subscription, error) {
	if len(sub.Endpoint) > MaxEndpoint {
		return Subscription{}, fmt.Errorf("a push endpoint can be %d characters at most", MaxEndpoint)
	}
	for _, c := range []byte(sub.Endpoint) {
		if c <= ' ' || c > '~' {
			return Subscription{}, errors.New("a push endpoint must be printable ASCII")
		}
	}
	if err := CheckEndpoint(sub.Endpoint, hosts); err != nil {
		return Subscription{}, err
	}
	key, err := b64.DecodeString(strings.TrimRight(sub.P256DH, "="))
	if err == nil {
		_, err = ecdh.P256().NewPublicKey(key)
	}
	if err != nil {
		return Subscription{}, errors.New("the subscription's p256dh isn't a P-256 public key in base64url")
	}
	auth, err := b64.DecodeString(strings.TrimRight(sub.Auth, "="))
	if err != nil || len(auth) != 16 {
		return Subscription{}, errors.New("the subscription's auth isn't 16 bytes in base64url")
	}
	return Subscription{Endpoint: sub.Endpoint, P256DH: b64.EncodeToString(key), Auth: b64.EncodeToString(auth)}, nil
}

// MaxPayload is the most a message can hold. Push services take bodies of
// up to 4096 bytes, and encryption adds an 86-byte header, a 16-byte tag
// and a byte that ends the message.
const MaxPayload = 4096 - 86 - 16 - 1

// encrypt encrypts payload for sub's browser alone, as RFC 8291 says, from
// a key pair and a salt made for this message only.
func encrypt(payload []byte, sub Subscription, ephemeral *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	if len(payload) > MaxPayload {
		return nil, fmt.Errorf("a push message can hold at most %d bytes", MaxPayload)
	}
	uaPublic, err := b64.DecodeString(strings.TrimRight(sub.P256DH, "="))
	if err != nil {
		return nil, errors.New("the subscription's p256dh key isn't base64url")
	}
	ua, err := ecdh.P256().NewPublicKey(uaPublic)
	if err != nil {
		return nil, errors.New("the subscription's p256dh key isn't a P-256 key")
	}
	auth, err := b64.DecodeString(strings.TrimRight(sub.Auth, "="))
	if err != nil || len(auth) != 16 {
		return nil, errors.New("the subscription's auth secret isn't 16 bytes of base64url")
	}
	secret, err := ephemeral.ECDH(ua)
	if err != nil {
		return nil, err
	}
	asPublic := ephemeral.PublicKey().Bytes()

	// The browser's secret and the shared secret make one key; the salt
	// makes from it the content key and nonce for this message.
	ikm, err := hkdf.Key(sha256.New, secret, auth, "WebPush: info\x00"+string(uaPublic)+string(asPublic), 32)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	// The header (RFC 8188): the salt, the record size, and the key the
	// browser needs to work out the same secrets. The message is one
	// record, ended by a 2.
	header := make([]byte, 0, 86+len(payload)+1+16)
	header = append(header, salt...)
	header = binary.BigEndian.AppendUint32(header, 4096)
	header = append(header, byte(len(asPublic)))
	header = append(header, asPublic...)
	return gcm.Seal(header, nonce, append(bytes.Clone(payload), 2), nil), nil
}

// authorization signs a token for the push service at endpoint, for 12
// hours, naming contact if it isn't empty.
func (k Keys) authorization(endpoint, contact string, now time.Time) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	claims := map[string]any{"aud": u.Scheme + "://" + u.Host, "exp": now.Add(12 * time.Hour).Unix()}
	if contact != "" {
		claims["sub"] = contact
	}
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signed := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64.EncodeToString(body)
	hash := sha256.Sum256([]byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, k.private, hash[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return "vapid t=" + signed + "." + b64.EncodeToString(sig) + ", k=" + k.Public(), nil
}

// CheckContact returns an error unless contact is a mailto: or https: URL,
// as Apple's push service insists.
func CheckContact(contact string) error {
	u, err := url.Parse(contact)
	if err != nil || (u.Scheme != "mailto" || u.Opaque == "") && (u.Scheme != "https" || u.Host == "") {
		return errors.New("a push contact must be a mailto: or https: URL")
	}
	return nil
}

// Message is what to send.
type Message struct {
	Payload []byte
	// TTL is how long the push service keeps the message for a browser
	// that can't take it yet, as on a phone that's off.
	TTL time.Duration
	// Topic, if set, has a newer message replace one with the same topic
	// still waiting to be delivered. Up to 32 letters, digits, - and _.
	Topic string
}

// A Sender sends messages, signed with its keys.
type Sender struct {
	Keys Keys
	// Contact is a mailto: or https: URL at which the push services can
	// reach whoever runs the server. Apple's refuses messages without one.
	Contact string
	// Hosts are the push services to send to. Nil means Hosts.
	Hosts []string
	// Client sends the requests. Nil means one that waits 30 seconds at
	// most, and follows no redirects.
	Client *http.Client
}

// ErrGone means the browser's subscription has ended, as when someone
// turns notifications off, or the browser forgets the site: send nothing
// more to it.
var ErrGone = errors.New("the browser's subscription has ended")

// Error is a push service refusing a message, or failing to answer.
type Error struct {
	Status int    // 0 if no answer came
	Reason string // what the push service said, if anything
	// Retry says whether sending it again later may work.
	Retry bool
	err   error
}

func (e *Error) Error() string {
	if e.Status == 0 {
		return "the push service didn't answer: " + e.err.Error()
	}
	s := "the push service answered " + strconv.Itoa(e.Status)
	if e.Reason != "" {
		s += ": " + e.Reason
	}
	return s
}

func (e *Error) Unwrap() error { return e.err }

// Retry says whether err is worth sending again, later.
func Retry(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Retry
}

var defaultClient = &http.Client{
	Timeout: 30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// Send encrypts m for sub's browser, and hands it to its push service. It
// returns ErrGone if the subscription has ended, and an *Error if the push
// service refused it or couldn't be reached.
func (s *Sender) Send(ctx context.Context, sub Subscription, m Message) error {
	hosts := s.Hosts
	if hosts == nil {
		hosts = Hosts
	}
	if err := CheckEndpoint(sub.Endpoint, hosts); err != nil {
		return err
	}
	ephemeral, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	body, err := encrypt(m.Payload, sub, ephemeral, randomBytes(16))
	if err != nil {
		return err
	}
	auth, err := s.Keys.authorization(sub.Endpoint, s.Contact, time.Now())
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("TTL", strconv.Itoa(int(m.TTL/time.Second)))
	req.Header.Set("Urgency", "normal")
	if m.Topic != "" {
		req.Header.Set("Topic", m.Topic)
	}
	client := s.Client
	if client == nil {
		client = defaultClient
	}
	res, err := client.Do(req)
	if err != nil {
		// Not the *url.Error itself: it quotes the endpoint, which is as
		// good as the browser's address, and errors end up in logs.
		if u, ok := err.(*url.Error); ok {
			err = u.Err
		}
		var dns *net.DNSError
		// The request may not have reached the push service: try again,
		// unless the host doesn't exist at all.
		return &Error{Retry: !(errors.As(err, &dns) && dns.IsNotFound), err: err}
	}
	defer res.Body.Close()
	said, _ := io.ReadAll(io.LimitReader(res.Body, 512))
	switch {
	case res.StatusCode >= 200 && res.StatusCode < 300:
		return nil
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone:
		return ErrGone
	default:
		retry := res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500
		return &Error{Status: res.StatusCode, Reason: printable(said), Retry: retry}
	}
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

// printable keeps the first 200 printable characters of what a push service
// said, for a log.
func printable(b []byte) string {
	s := strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, strings.ToValidUTF8(string(b), ""))
	r := []rune(strings.TrimSpace(s))
	if len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return string(r)
}
