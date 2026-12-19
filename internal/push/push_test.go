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
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func unb64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := b64.DecodeString(s)
	if err != nil {
		t.Fatalf("%q: %v", s, err)
	}
	return b
}

// The example in RFC 8291, Appendix A: the same keys and salt must give
// exactly the same message.
func TestEncryptAsRFC8291Says(t *testing.T) {
	asPrivate, err := ecdh.P256().NewPrivateKey(unb64(t, "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	if got := b64.EncodeToString(asPrivate.PublicKey().Bytes()); got != "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8" {
		t.Fatalf("the application server's public key is %s", got)
	}
	sub := Subscription{
		P256DH: "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4",
		Auth:   "BTBZMqHH6r4Tts7J_aSIgg",
	}
	plaintext := unb64(t, "V2hlbiBJIGdyb3cgdXAsIEkgd2FudCB0byBiZSBhIHdhdGVybWVsb24")
	body, err := encrypt(plaintext, sub, asPrivate, unb64(t, "DGv6ra1nlYgDCS1FRnbzlw"))
	if err != nil {
		t.Fatal(err)
	}
	if len(body) != 86+len(plaintext)+1+16 {
		t.Fatalf("%d bytes", len(body))
	}
	if got, want := b64.EncodeToString(body[:86]), "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8"; got != want {
		t.Errorf("header\n got %s\nwant %s", got, want)
	}
	if got, want := b64.EncodeToString(body[86:]), "8pfeW0KbunFT06SuDKoJH9Ql87S1QUrdirN6GcG7sFz1y1sqLgVi1VhjVkHsUoEsbI_0LpXMuGvnzQ"; got != want {
		t.Errorf("ciphertext\n got %s\nwant %s", got, want)
	}

	// And the browser, with its private key, reads it.
	uaPrivate, err := ecdh.P256().NewPrivateKey(unb64(t, "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"))
	if err != nil {
		t.Fatal(err)
	}
	if got := decrypt(t, body, uaPrivate, unb64(t, sub.Auth)); !bytes.Equal(got, plaintext) {
		t.Errorf("decrypted %q", got)
	}
}

// decrypt is the browser's side of RFC 8291.
func decrypt(t *testing.T, body []byte, ua *ecdh.PrivateKey, auth []byte) []byte {
	t.Helper()
	if len(body) < 21 || binary.BigEndian.Uint32(body[16:20]) != 4096 || len(body) < 21+int(body[20]) {
		t.Fatalf("a header of %d bytes", len(body))
	}
	salt, asPublic, ciphertext := body[:16], body[21:21+int(body[20])], body[21+int(body[20]):]
	as, err := ecdh.P256().NewPublicKey(asPublic)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := ua.ECDH(as)
	if err != nil {
		t.Fatal(err)
	}
	ikm, _ := hkdf.Key(sha256.New, secret, auth, "WebPush: info\x00"+string(ua.PublicKey().Bytes())+string(asPublic), 32)
	cek, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		t.Fatalf("the browser can't read it: %v", err)
	}
	plain = bytes.TrimRight(plain, "\x00")
	if len(plain) == 0 || plain[len(plain)-1] != 2 {
		t.Fatal("the message isn't ended by a 2, as a last record must be")
	}
	return plain[:len(plain)-1]
}

func TestKeysCanBeKept(t *testing.T) {
	k, err := NewKeys()
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParseKeys(k.Private())
	if err != nil {
		t.Fatal(err)
	}
	if again.Public() != k.Public() || len(unb64(t, k.Public())) != 65 || len(k.Private()) != 32 {
		t.Errorf("kept %x, public %s, read back %s", k.Private(), k.Public(), again.Public())
	}
	if _, err := ParseKeys([]byte("not a key")); err == nil {
		t.Error("read a key from nonsense")
	}
}

func TestOnlyPushServicesAreEndpoints(t *testing.T) {
	for endpoint, ok := range map[string]bool{
		"https://fcm.googleapis.com/fcm/send/dYx:APA91b":                    true,
		"https://updates.push.services.mozilla.com/wpush/v2/gAAAAA":         true,
		"https://wns2-par02p.notify.windows.com/w/?token=BQYAAAB":           true,
		"https://web.push.apple.com/QGuQyavXutnMH":                          true,
		"https://FCM.googleapis.com:443/fcm/send/x":                         true,
		"http://fcm.googleapis.com/fcm/send/x":                              false,
		"https://fcm.googleapis.com:8443/fcm/send/x":                        false,
		"https://evilnotify.windows.com/w/":                                 false,
		"https://notify.windows.com.evil.example/w/":                        false,
		"https://user:pass@fcm.googleapis.com/fcm/send/x":                   false,
		"https://127.0.0.1/push":                                            false,
		"https://169.254.169.254/latest/meta-data":                          false,
		"https://localhost/push":                                            false,
		"https:fcm.googleapis.com/fcm/send/x":                               false,
		"not a url at all":                                                  false,
		"https://push.apple.com.":                                           false,
		"https://fcm.googleapis.com\\@evil.example/":                        false,
		"https://updates.push.services.mozilla.com#@evil.example/":          true,
		"https://wns2-par02p.notify.windows.com/w/?token=x#frag@127.0.0.1/": true,
	} {
		if err := CheckEndpoint(endpoint, Hosts); (err == nil) != ok {
			t.Errorf("%q: %v, want ok=%v", endpoint, err, ok)
		}
	}
}

func TestContacts(t *testing.T) {
	for contact, ok := range map[string]bool{
		"mailto:reminders@eranos.example": true,
		"https://eranos.example":          true,
		"https://eranos.example/contact":  true,
		"mailto:":                         false,
		"https://":                        false,
		"http://eranos.example":           false,
		"reminders@eranos.example":        false,
		"":                                false,
	} {
		if err := CheckContact(contact); (err == nil) != ok {
			t.Errorf("%q: %v, want ok=%v", contact, err, ok)
		}
	}
}

// pushService is a fake push service, which answers each message with
// status, and keeps the last.
type pushService struct {
	*httptest.Server
	status  int
	header  http.Header
	body    []byte
	reached int
}

func newPushService(t *testing.T) *pushService {
	p := &pushService{status: http.StatusCreated}
	p.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.reached++
		p.header = r.Header.Clone()
		p.body, _ = io.ReadAll(r.Body)
		if p.status == http.StatusMovedPermanently {
			w.Header().Set("Location", "https://127.0.0.1:1/elsewhere")
		}
		w.WriteHeader(p.status)
		w.Write([]byte(`{"reason":"BadJwtToken"}`))
	}))
	t.Cleanup(p.Close)
	return p
}

// sender sends to p, as if it were a push service.
func (p *pushService) sender(t *testing.T) *Sender {
	keys, err := NewKeys()
	if err != nil {
		t.Fatal(err)
	}
	client := p.Client()
	client.CheckRedirect = defaultClient.CheckRedirect
	return &Sender{Keys: keys, Contact: "mailto:reminders@eranos.example", Hosts: []string{p.Listener.Addr().String()}, Client: client}
}

// browser is a subscription, with what the browser keeps to itself.
type browser struct {
	Subscription
	private *ecdh.PrivateKey
	auth    []byte
}

func newBrowser(t *testing.T, endpoint string) browser {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := randomBytes(16)
	return browser{Subscription{endpoint, b64.EncodeToString(k.PublicKey().Bytes()), b64.EncodeToString(auth)}, k, auth}
}

// A message reaches the push service encrypted for the browser, which can
// read it, signed with the server's key, for the push service and for 12
// hours, and naming the server's contact.
func TestSend(t *testing.T) {
	p := newPushService(t)
	s := p.sender(t)
	b := newBrowser(t, p.URL+"/push/abc")
	payload := []byte(`{"title":"Sri Petaling house","body":"You owe Mei RM50.00."}`)
	if err := s.Send(t.Context(), b.Subscription, Message{Payload: payload, TTL: 24 * time.Hour, Topic: "reminder-1"}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"Content-Encoding": "aes128gcm",
		"Content-Type":     "application/octet-stream",
		"TTL":              "86400",
		"Topic":            "reminder-1",
		"Urgency":          "normal",
	} {
		if got := p.header.Get(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if got := decrypt(t, p.body, b.private, b.auth); !bytes.Equal(got, payload) {
		t.Errorf("the browser read %q", got)
	}

	// Authorization: vapid t=<JWT>, k=<the server's public key>
	t1, k1, ok := strings.Cut(strings.TrimPrefix(p.header.Get("Authorization"), "vapid t="), ", k=")
	if !ok || k1 != s.Keys.Public() {
		t.Fatalf("Authorization: %q", p.header.Get("Authorization"))
	}
	parts := strings.Split(t1, ".")
	if len(parts) != 3 {
		t.Fatalf("a JWT of %d parts", len(parts))
	}
	if h := string(unb64(t, parts[0])); h != `{"typ":"JWT","alg":"ES256"}` {
		t.Errorf("JWT header %s", h)
	}
	var claims struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(unb64(t, parts[1]), &claims); err != nil {
		t.Fatal(err)
	}
	if exp := time.Until(time.Unix(claims.Exp, 0)); claims.Aud != p.URL || claims.Sub != s.Contact || exp < 11*time.Hour || exp > 12*time.Hour {
		t.Errorf("claims %+v, for %s", claims, exp)
	}
	public, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), unb64(t, k1))
	if err != nil {
		t.Fatal(err)
	}
	sig := unb64(t, parts[2])
	hash := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(sig) != 64 || !ecdsa.Verify(public, hash[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Error("the JWT isn't signed with the server's key")
	}
}

// What each answer from a push service means.
func TestPushServiceAnswers(t *testing.T) {
	p := newPushService(t)
	s := p.sender(t)
	b := newBrowser(t, p.URL+"/push/abc")
	for _, c := range []struct {
		status int
		gone   bool
		retry  bool
	}{
		{201, false, false},
		{404, true, false},
		{410, true, false},
		{429, false, true},
		{500, false, true},
		{503, false, true},
		{400, false, false},
		{403, false, false},
		{413, false, false},
		{301, false, false}, // and not followed
	} {
		p.status = c.status
		p.reached = 0
		err := s.Send(t.Context(), b.Subscription, Message{Payload: []byte("hi"), TTL: time.Minute})
		if errors.Is(err, ErrGone) != c.gone || Retry(err) != c.retry || (c.status < 300) != (err == nil) || p.reached != 1 {
			t.Errorf("%d: %v (retry %v), reached %d time(s)", c.status, err, Retry(err), p.reached)
		}
		var e *Error
		if c.status >= 300 && !c.gone && (!errors.As(err, &e) || e.Status != c.status || !strings.Contains(e.Error(), strconv.Itoa(c.status)+": {\"reason\":\"BadJwtToken\"}")) {
			t.Errorf("%d: %v", c.status, err)
		}
	}

	// No answer at all: try again later.
	p.Close()
	err := s.Send(t.Context(), b.Subscription, Message{Payload: []byte("hi")})
	if !Retry(err) || errors.Is(err, ErrGone) {
		t.Errorf("with the push service down: %v (retry %v)", err, Retry(err))
	}
	// Errors are logged: they mustn't quote the endpoint.
	if err == nil || strings.Contains(err.Error(), b.Endpoint) || strings.Contains(err.Error(), "/push/") {
		t.Errorf("the error quotes the endpoint: %v", err)
	}
}

// Nothing goes out to an endpoint that isn't a push service, or with
// keys that can't be right, or that won't fit in one message.
func TestWhatIsntSent(t *testing.T) {
	p := newPushService(t)
	s := p.sender(t)
	b := newBrowser(t, p.URL+"/push/abc")
	elsewhere := b.Subscription
	elsewhere.Endpoint = "https://127.0.0.1:1/push"
	badKey := b.Subscription
	badKey.P256DH = b64.EncodeToString(make([]byte, 65))
	badAuth := b.Subscription
	badAuth.Auth = b64.EncodeToString(make([]byte, 8))
	for name, c := range map[string]struct {
		sub     Subscription
		payload []byte
	}{
		"another host":                  {elsewhere, []byte("hi")},
		"a key that isn't on P-256":     {badKey, []byte("hi")},
		"an auth secret of 8 bytes":     {badAuth, []byte("hi")},
		"a payload too long":            {b.Subscription, make([]byte, MaxPayload+1)},
		"a payload just long enough ok": {b.Subscription, make([]byte, MaxPayload)},
	} {
		p.reached = 0
		err := s.Send(context.Background(), c.sub, Message{Payload: c.payload})
		if ok := strings.HasSuffix(name, " ok"); (err == nil) != ok || p.reached != map[bool]int{true: 1, false: 0}[ok] {
			t.Errorf("%s: %v, reached %d time(s)", name, err, p.reached)
		}
		if err != nil && Retry(err) {
			t.Errorf("%s: worth retrying, says %v", name, err)
		}
	}
	if got := len(p.body); got != 4096 {
		t.Errorf("the longest message is %d bytes, want 4096", got)
	}
}

// A subscription is taken only if a browser could have made it, and its
// keys come back in one form.
func TestSubscriptionsAreChecked(t *testing.T) {
	// The key from RFC 8291's example, which has - and _ in base64url, as
	// + and / in base64.
	good := Subscription{
		Endpoint: "https://fcm.googleapis.com/fcm/send/abc:def",
		P256DH:   "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4",
		Auth:     "BTBZMqHH6r4Tts7J_aSIgg",
	}
	if got, err := good.Checked(Hosts); err != nil || got != good {
		t.Fatalf("a browser's subscription: %+v, %v", got, err)
	}
	padded := good
	padded.P256DH += "="
	padded.Auth += "=="
	if got, err := padded.Checked(Hosts); err != nil || got != good {
		t.Errorf("with padding: %+v, %v", got, err)
	}

	key, _ := b64.DecodeString(good.P256DH)
	offCurve := append([]byte{4}, make([]byte, 64)...)
	for name, change := range map[string]func(*Subscription){
		"too long":        func(s *Subscription) { s.Endpoint += strings.Repeat("a", MaxEndpoint) },
		"not ASCII":       func(s *Subscription) { s.Endpoint += "é" },
		"a space":         func(s *Subscription) { s.Endpoint += " x" },
		"a control":       func(s *Subscription) { s.Endpoint += "\n" },
		"not a service":   func(s *Subscription) { s.Endpoint = "https://example.com/push" },
		"not https":       func(s *Subscription) { s.Endpoint = "http://fcm.googleapis.com/fcm/send/abc" },
		"no key":          func(s *Subscription) { s.P256DH = "" },
		"key not base64":  func(s *Subscription) { s.P256DH = "not a key!" },
		"key short":       func(s *Subscription) { s.P256DH = b64.EncodeToString(key[:64]) },
		"key off curve":   func(s *Subscription) { s.P256DH = b64.EncodeToString(offCurve) },
		"key in base64":   func(s *Subscription) { s.P256DH = base64.StdEncoding.EncodeToString(key) },
		"no auth":         func(s *Subscription) { s.Auth = "" },
		"auth short":      func(s *Subscription) { s.Auth = b64.EncodeToString(make([]byte, 15)) },
		"auth long":       func(s *Subscription) { s.Auth = b64.EncodeToString(make([]byte, 17)) },
		"auth not base64": func(s *Subscription) { s.Auth = "????????????????????????" },
	} {
		s := good
		change(&s)
		if got, err := s.Checked(Hosts); err == nil {
			t.Errorf("%s: taken as %+v", name, got)
		}
	}
	if s := good; true {
		s.Endpoint += strings.Repeat("a", MaxEndpoint-len(s.Endpoint))
		if _, err := s.Checked(Hosts); err != nil {
			t.Errorf("an endpoint of %d characters: %v", MaxEndpoint, err)
		}
	}
}
