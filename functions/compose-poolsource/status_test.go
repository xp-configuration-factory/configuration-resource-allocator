package main

import "testing"

func TestQuotedList(t *testing.T) {
	cases := map[string]struct {
		items []string
		want  string
	}{
		"One":          {[]string{"vpc-a"}, `['vpc-a']`},
		"Several":      {[]string{"vpc-a", "vpc-b"}, `['vpc-a', 'vpc-b']`},
		"SingleQuote":  {[]string{"it's"}, `["it's"]`},
		"DoubleQuote":  {[]string{`a "b"`}, `['a "b"']`},
		"BothQuotes":   {[]string{`it's "b"`}, `['it\'s "b"']`},
		"Backslash":    {[]string{`a\b`}, `['a\\b']`},
		"Whitespace":   {[]string{"a b\n\r\t"}, `['a b\n\r\t']`},
		"Printable":    {[]string{"é世😀"}, `['é世😀']`},
		"NotPrintable": {[]string{"\x00\u00a0\u200b\U000e0001"}, `['\x00\xa0\u200b\U000e0001']`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := quotedList(tc.items); got != tc.want {
				t.Errorf("want %s, got %s", tc.want, got)
			}
		})
	}
}
