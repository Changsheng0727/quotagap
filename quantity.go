package main

import (
	"fmt"
	"math/big"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Quantity is a Kubernetes resource quantity such as "500m", "1.5", "2Gi" or
// "1e3", held as an exact rational number. binary remembers whether it was
// written with a power-of-two suffix, which only changes how it is printed.
type Quantity struct {
	v      *big.Rat
	binary bool
}

var binarySuffixes = []struct {
	s string
	n int64
}{
	{"Ki", 1 << 10}, {"Mi", 1 << 20}, {"Gi", 1 << 30}, {"Ti", 1 << 40}, {"Pi", 1 << 50}, {"Ei", 1 << 60},
}

var decimalSuffixes = []struct {
	s   string
	exp int
}{
	{"n", -9}, {"u", -6}, {"m", -3}, {"k", 3}, {"M", 6}, {"G", 9}, {"T", 12}, {"P", 15}, {"E", 18},
}

func pow10(exp int) *big.Rat {
	r := new(big.Rat).SetInt64(1)
	ten := new(big.Rat).SetInt64(10)
	if exp >= 0 {
		for i := 0; i < exp; i++ {
			r.Mul(r, ten)
		}
		return r
	}
	for i := 0; i < -exp; i++ {
		r.Quo(r, ten)
	}
	return r
}

// ParseQuantity follows the grammar in the Kubernetes API reference:
// a signed decimal number followed by a binary suffix (Ki ... Ei), a decimal
// suffix (n, u, m, "", k, M, G, T, P, E) or an exponent (e3, E-2).
func ParseQuantity(s string) (Quantity, error) {
	orig := s
	if s == "" {
		return Quantity{}, fmt.Errorf("empty quantity")
	}
	num := s
	mult := new(big.Rat).SetInt64(1)
	binary := false
	found := false
	for _, b := range binarySuffixes {
		if strings.HasSuffix(s, b.s) {
			num = strings.TrimSuffix(s, b.s)
			mult.SetInt64(b.n)
			binary = true
			found = true
			break
		}
	}
	if !found {
		if i := strings.IndexAny(s, "eE"); i > 0 && i < len(s)-1 && isExponent(s[i+1:]) {
			num = s[:i]
			var exp int
			if _, err := fmt.Sscanf(s[i+1:], "%d", &exp); err != nil || exp > 30 || exp < -30 {
				return Quantity{}, fmt.Errorf("quantity %q has a bad exponent", orig)
			}
			mult = pow10(exp)
			found = true
		}
	}
	if !found {
		for _, d := range decimalSuffixes {
			if strings.HasSuffix(s, d.s) {
				num = strings.TrimSuffix(s, d.s)
				mult = pow10(d.exp)
				break
			}
		}
	}
	if !validNumber(num) {
		return Quantity{}, fmt.Errorf("%q is not a valid quantity", orig)
	}
	r, ok := new(big.Rat).SetString(num)
	if !ok {
		return Quantity{}, fmt.Errorf("%q is not a valid quantity", orig)
	}
	r.Mul(r, mult)
	return Quantity{v: r, binary: binary}, nil
}

func isExponent(s string) bool {
	if s[0] == '+' || s[0] == '-' {
		s = s[1:]
	}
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

func validNumber(s string) bool {
	if s != "" && (s[0] == '+' || s[0] == '-') {
		s = s[1:]
	}
	if s == "" || s == "." {
		return false
	}
	dots := 0
	for _, c := range s {
		switch {
		case c == '.':
			dots++
		case c < '0' || c > '9':
			return false
		}
	}
	return dots <= 1
}

// UnmarshalYAML accepts a scalar: 1, 0.5, "500m", 2Gi.
func (q *Quantity) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: a quantity must be a single value", n.Line)
	}
	p, err := ParseQuantity(strings.TrimSpace(n.Value))
	if err != nil {
		return fmt.Errorf("line %d: %v", n.Line, err)
	}
	*q = p
	return nil
}

func Q(s string) Quantity {
	q, err := ParseQuantity(s)
	if err != nil {
		panic(err)
	}
	return q
}

func zero() Quantity { return Quantity{v: new(big.Rat)} }

func (q Quantity) rat() *big.Rat {
	if q.v == nil {
		return new(big.Rat)
	}
	return q.v
}

func (q Quantity) Add(o Quantity) Quantity {
	return Quantity{v: new(big.Rat).Add(q.rat(), o.rat()), binary: q.binary || o.binary}
}

func (q Quantity) Sub(o Quantity) Quantity {
	return Quantity{v: new(big.Rat).Sub(q.rat(), o.rat()), binary: q.binary || o.binary}
}

func (q Quantity) Mul(n int64) Quantity {
	return Quantity{v: new(big.Rat).Mul(q.rat(), new(big.Rat).SetInt64(n)), binary: q.binary}
}

func (q Quantity) Cmp(o Quantity) int { return q.rat().Cmp(o.rat()) }
func (q Quantity) Sign() int          { return q.rat().Sign() }
func (q Quantity) IsZero() bool       { return q.rat().Sign() == 0 }

func maxQ(a, b Quantity) Quantity {
	if a.Cmp(b) >= 0 {
		return a
	}
	return b
}

// Div returns how many whole times o fits in q (o > 0).
func (q Quantity) Div(o Quantity) int64 {
	r := new(big.Rat).Quo(q.rat(), o.rat())
	i := new(big.Int).Quo(r.Num(), r.Denom())
	if !i.IsInt64() {
		return 1 << 62
	}
	return i.Int64()
}

// Ratio returns q/o as a float for messages.
func (q Quantity) Ratio(o Quantity) float64 {
	f, _ := new(big.Rat).Quo(q.rat(), o.rat()).Float64()
	return f
}

// String prints the quantity the way Kubernetes usually shows it: binary
// suffixes when it was written with one and divides evenly, otherwise
// decimal suffixes, milli-units for fractions.
func (q Quantity) String() string {
	r := q.rat()
	if r.Sign() == 0 {
		return "0"
	}
	neg := r.Sign() < 0
	a := new(big.Rat).Abs(r)
	s := formatPositive(a, q.binary)
	if neg {
		return "-" + s
	}
	return s
}

func formatPositive(a *big.Rat, binary bool) string {
	if a.IsInt() {
		n := a.Num()
		if binary {
			for i := len(binarySuffixes) - 1; i >= 0; i-- {
				b := big.NewInt(binarySuffixes[i].n)
				if new(big.Int).Rem(n, b).Sign() == 0 {
					return new(big.Int).Quo(n, b).String() + binarySuffixes[i].s
				}
			}
			return n.String()
		}
		for _, d := range []struct {
			s   string
			exp int64
		}{{"E", 18}, {"P", 15}, {"T", 12}, {"G", 9}, {"M", 6}, {"k", 3}} {
			b := new(big.Int).Exp(big.NewInt(10), big.NewInt(d.exp), nil)
			if new(big.Int).Rem(n, b).Sign() == 0 {
				return new(big.Int).Quo(n, b).String() + d.s
			}
		}
		return n.String()
	}
	for _, d := range []struct {
		s   string
		exp int
	}{{"m", 3}, {"u", 6}, {"n", 9}} {
		m := new(big.Rat).Mul(a, pow10(d.exp))
		if m.IsInt() {
			return m.Num().String() + d.s
		}
	}
	// Kubernetes rounds anything finer than a nano-unit up.
	m := new(big.Rat).Mul(a, pow10(9))
	i := new(big.Int).Quo(m.Num(), m.Denom())
	return new(big.Int).Add(i, big.NewInt(1)).String() + "n"
}

// ResourceList maps a resource name to a quantity.
type ResourceList map[string]Quantity

func (r ResourceList) clone() ResourceList {
	out := ResourceList{}
	for k, v := range r {
		out[k] = v
	}
	return out
}
