package store

import (
	"reflect"
	"testing"
)

func TestSearchTerms(t *testing.T) {
	cases := []struct {
		q        string
		inc, exc []string
	}{
		{"link down", []string{"link", "down"}, nil},
		{`"link down" -ether1`, []string{"link down"}, []string{"ether1"}},
		{`  pppoe   -"user logged"  falha `, []string{"pppoe", "falha"}, []string{"user logged"}},
		{`"sem fim`, []string{"sem fim"}, nil},
		{"- solto", []string{"-", "solto"}, nil},
		{"", nil, nil},
	}
	for _, c := range cases {
		inc, exc := SearchTerms(c.q)
		if !reflect.DeepEqual(inc, c.inc) || !reflect.DeepEqual(exc, c.exc) {
			t.Errorf("%q: obtive %q / %q, esperado %q / %q", c.q, inc, exc, c.inc, c.exc)
		}
	}
}
