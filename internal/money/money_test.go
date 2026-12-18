package money

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestParse(t *testing.T) {
	good := map[string]Sen{
		"12":             1200,
		"12.5":           1250,
		"12.50":          1250,
		"0.05":           5,
		"0":              0,
		" 7.10 ":         710,
		"RM12.50":        1250,
		"rm 3":           300,
		"9999999999.99":  999_999_999_999,
		"0000000012.30":  1230,
		"1234567890":     123_456_789_000,
		"1234567890.01":  123_456_789_001,
		"RM  1234567890": 123_456_789_000,
	}
	for in, want := range good {
		got, err := Parse(in)
		if err != nil || got != want {
			t.Errorf("Parse(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "RM", ".5", "12.", "12.345", "-1", "+1", "1,000", "1e3", "12.5.0", "abc", "12 50", "10000000000"} {
		if _, err := Parse(in); !errors.Is(err, ErrFormat) {
			t.Errorf("Parse(%q): want ErrFormat, got %v", in, err)
		}
	}
}

func TestString(t *testing.T) {
	for v, want := range map[Sen]string{0: "0.00", 5: "0.05", 1250: "12.50", -305: "-3.05", 100: "1.00"} {
		if got := v.String(); got != want {
			t.Errorf("Sen(%d).String() = %q, want %q", v, got, want)
		}
	}
}

func TestJSON(t *testing.T) {
	var v struct{ A Sen }
	if err := json.Unmarshal([]byte(`{"A":"182.40"}`), &v); err != nil || v.A != 18240 {
		t.Fatalf("unmarshal: %d, %v", v.A, err)
	}
	// A number, not a string, is refused: it may already have been rounded.
	if err := json.Unmarshal([]byte(`{"A":182.4}`), &v); !errors.Is(err, ErrFormat) {
		t.Fatalf("unmarshal of a JSON number: want ErrFormat, got %v", err)
	}
	b, err := json.Marshal(struct{ A Sen }{-1250})
	if err != nil || string(b) != `{"A":"-12.50"}` {
		t.Fatalf("marshal: %s, %v", b, err)
	}
}
