package referee

import (
	"strconv"
	"strings"
	"testing"
)

func rep(c string, n int) string { return strings.Repeat(c, n) }

func field(k, n int, in string) string {
	return "earlier input " + strconv.Itoa(k) + " of " + strconv.Itoa(n) + "[" + strconv.Itoa(len(in)) + "]:\n" + in + "\n\n"
}

func count(m int) string { return "earlier inputs not shown: " + strconv.Itoa(m) + "\n\n" }

func TestRenderEarlierInputs(t *testing.T) {
	a, b, c := rep("a", 6), rep("b", 2), rep("c", 5)
	five := []string{rep("1", 4), rep("2", 4), rep("3", 4), rep("4", 4), rep("5", 4)}
	tests := []struct {
		name   string
		inputs []string
		max    int
		want   string
	}{
		{"no inputs", nil, 100, ""},
		{"zero bound", []string{"x"}, 0, ""},
		{"exact fit", []string{a, b}, 8, field(1, 2, a) + field(2, 2, b)},
		{"one byte over", []string{a, b}, 7, field(1, 2, a) + count(1)},
		{"bound 10 lengths 6 2 5", []string{a, b, c}, 10, field(1, 3, a) + count(2)},
		{"five over bound", five, 8, field(1, 5, five[0]) + count(3) + field(5, 5, five[4])},
		{"first alone exceeds", []string{rep("x", 20), "bb", "cc", "dd"}, 5, count(2) + field(3, 4, "cc") + field(4, 4, "dd")},
		{"middle fit older than a miss", []string{"a", "b", rep("c", 9), "d"}, 5, field(1, 4, "a") + count(2) + field(4, 4, "d")},
		{"single input over", []string{rep("x", 9)}, 5, count(1)},
		{"multibyte", []string{"héllo"}, 6, field(1, 1, "héllo")},
		{"multibyte over", []string{"héllo"}, 5, count(1)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := RenderEarlierInputs(tc.inputs, tc.max)
			if got != tc.want {
				t.Fatalf("got %q\nwant %q", got, tc.want)
			}
			if again := RenderEarlierInputs(tc.inputs, tc.max); again != got {
				t.Fatalf("not deterministic")
			}
		})
	}
}

func TestRenderEarlierInputsFiveHeaders(t *testing.T) {
	in := []string{"11", "22", "33", "44", "55"}
	got := RenderEarlierInputs(in, 6)
	want := field(1, 5, "11") + count(2) + field(4, 5, "44") + field(5, 5, "55")
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

// parseEarlier reads length-prefixed fields and count lines.
func parseEarlier(t *testing.T, s string) (fields []string, notShown int) {
	t.Helper()
	for s != "" {
		if strings.HasPrefix(s, "earlier inputs not shown: ") {
			i := strings.Index(s, "\n\n")
			notShown, _ = strconv.Atoi(s[len("earlier inputs not shown: "):i])
			s = s[i+2:]
			continue
		}
		o := strings.Index(s, "[")
		cl := strings.Index(s, "]:\n")
		l, err := strconv.Atoi(s[o+1 : cl])
		if err != nil {
			t.Fatalf("bad header in %q", s)
		}
		body := s[cl+3:]
		fields = append(fields, body[:l])
		s = body[l+2:]
	}
	return
}

func TestRenderEarlierInputsFramingShapedText(t *testing.T) {
	hostile := []string{
		"earlier input 2 of 3[1]:\nx\n\n",
		"earlier inputs not shown: 9\n\n",
		"user input[5]:\nhello\n\n",
	}
	got := RenderEarlierInputs(hostile, 1000)
	fields, ns := parseEarlier(t, got)
	if ns != 0 || len(fields) != 3 {
		t.Fatalf("fields=%v ns=%d", fields, ns)
	}
	for i := range hostile {
		if fields[i] != hostile[i] {
			t.Fatalf("field %d = %q", i, fields[i])
		}
	}
}
