// Package money keeps amounts as whole sen (hundredths of a ringgit), so
// adding and splitting them never picks up floating-point error: 0.10 has no
// exact float, but it is exactly 10 sen.
package money

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Sen is an amount of money in sen: RM12.50 is 1250.
type Sen int64

// ErrFormat is returned for an amount that isn't a plain, non-negative
// number with at most two decimals.
var ErrFormat = errors.New("an amount must be a number like 12, 12.5 or 12.50")

// Parse reads an amount as people type it: "12", "12.5" or "12.50", with an
// optional "RM" in front. Negative amounts, fractions of a sen and anything
// over RM9,999,999,999.99 are refused, which keeps every sum far from the
// limits of int64.
func Parse(s string) (Sen, error) {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && strings.EqualFold(s[:2], "RM") {
		s = strings.TrimSpace(s[2:])
	}
	whole, frac, dot := strings.Cut(s, ".")
	if !digits(whole) || len(whole) > 10 || (dot && (!digits(frac) || len(frac) > 2)) {
		return 0, ErrFormat
	}
	frac += strings.Repeat("0", 2-len(frac))
	w, _ := strconv.ParseInt(whole, 10, 64)
	f, _ := strconv.ParseInt(frac, 10, 64)
	return Sen(w*100 + f), nil
}

func digits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// String formats the amount with two decimals: "12.50", "-3.05".
func (a Sen) String() string {
	sign, v := "", int64(a)
	if v < 0 {
		sign, v = "-", -v
	}
	return fmt.Sprintf("%s%d.%02d", sign, v/100, v%100)
}

// MarshalJSON writes the amount as a string ("12.50"), so no client reads
// it into a float.
func (a Sen) MarshalJSON() ([]byte, error) {
	return json.Marshal(a.String())
}

// UnmarshalJSON reads an amount sent as a string, by Parse's rules.
func (a *Sen) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return ErrFormat
	}
	v, err := Parse(s)
	if err != nil {
		return err
	}
	*a = v
	return nil
}
