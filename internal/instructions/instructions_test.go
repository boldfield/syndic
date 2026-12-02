package instructions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestValidName(t *testing.T) {
	good := []string{"AGENTS.md", "a", "a-b_c.d", ".hidden", "...", strings.Repeat("a", 64)}
	bad := []string{"", ".", "..", "a/b", "a b", "é", "a\n", strings.Repeat("a", 65)}
	for _, n := range good {
		if !ValidName(n) {
			t.Errorf("%q should be valid", n)
		}
	}
	for _, n := range bad {
		if ValidName(n) {
			t.Errorf("%q should be invalid", n)
		}
	}
}

func TestValidateNames(t *testing.T) {
	if err := ValidateNames(nil); err != nil {
		t.Fatal(err)
	}
	eight := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	if err := ValidateNames(eight); err != nil {
		t.Fatal(err)
	}
	if ValidateNames(append(eight, "i")) == nil {
		t.Error("ninth name accepted")
	}
	if ValidateNames([]string{"a", "b", "a"}) == nil {
		t.Error("duplicate accepted")
	}
	if ValidateNames([]string{"a/b"}) == nil {
		t.Error("bad name accepted")
	}
}

func TestCheckText(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain", "hello\n", ""},
		{"tabs and CRLF", "a\tb\r\nc\r\n", ""},
		{"empty", "", ""},
		{"not utf8", "a\xff\xfeb", ReasonNotText},
		{"escape char", "a\x1bb", ReasonControlCharacters},
		{"nul", "a\x00", ReasonControlCharacters},
		{"bare CR", "a\rb", ReasonControlCharacters},
		{"trailing CR", "a\r", ReasonControlCharacters},
		{"DEL", "a\x7f", ReasonControlCharacters},
		{"C1", "a\u0085b", ReasonControlCharacters},
		{"ALM", "a\u061cb", ReasonControlCharacters},
		{"LRM", "\u200e", ReasonControlCharacters},
		{"RLM", "\u200f", ReasonControlCharacters},
		{"LRE", "\u202a", ReasonControlCharacters},
		{"RLO", "a\u202eb", ReasonControlCharacters},
		{"LRI", "\u2066", ReasonControlCharacters},
		{"PDI", "\u2069", ReasonControlCharacters},
		{"just outside overrides", "\u2029\u202f\u2065\u206a", ""},
		{"non-ascii text", "héllo 世界", ""},
	}
	for _, c := range cases {
		if got := CheckText([]byte(c.in)); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestEscaped(t *testing.T) {
	got := Escaped([]byte("a\tb\r\nc\x1b\xe2\x80\xaeé\x7f~\\"))
	want := `a\x09b\x0d` + "\n" + `c\x1b\xe2\x80\xae\xc3\xa9\x7f~\x5c`
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func writeTemp(t *testing.T, data []byte) *os.File {
	t.Helper()
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestReadFile(t *testing.T) {
	r := ReadFile(writeTemp(t, []byte("hi")), 10)
	if r.Reason != "" || string(r.Data) != "hi" || r.Empty || r.Links != 1 {
		t.Errorf("unexpected %+v", r)
	}
	r = ReadFile(writeTemp(t, nil), 10)
	if r.Reason != "" || !r.Empty || len(r.Data) != 0 {
		t.Errorf("empty: %+v", r)
	}
	r = ReadFile(writeTemp(t, []byte("0123456789")), 10)
	if r.Reason != "" || len(r.Data) != 10 {
		t.Errorf("exact limit: %+v", r)
	}
	r = ReadFile(writeTemp(t, []byte("01234567890")), 10)
	if r.Reason != ReasonTooLarge || r.Data != nil {
		t.Errorf("over limit: %+v", r)
	}
}

func TestReadFileLinkCount(t *testing.T) {
	f := writeTemp(t, []byte("x"))
	if err := os.Link(f.Name(), f.Name()+"2"); err != nil {
		t.Skip("hard links unsupported")
	}
	if r := ReadFile(f, 10); r.Links != 2 {
		t.Errorf("links %d", r.Links)
	}
}

func TestReadFileNotRegular(t *testing.T) {
	d, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	if r := ReadFile(d, 10); r.Reason != ReasonNotRegular {
		t.Errorf("directory: %+v", r)
	}
	fifo := filepath.Join(t.TempDir(), "p")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	pf, err := os.OpenFile(fifo, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pf.Close() }()
	if r := ReadFile(pf, 10); r.Reason != ReasonNotRegular {
		t.Errorf("fifo: %+v", r)
	}
}

func TestReadFileUnreadable(t *testing.T) {
	f := writeTemp(t, []byte("x"))
	_ = f.Close()
	if r := ReadFile(f, 10); r.Reason != ReasonUnreadable {
		t.Errorf("closed: %+v", r)
	}
	if r := ReadFile(writeTemp(t, []byte("x")), 0); r.Reason != ReasonUnreadable {
		t.Errorf("bad limit: %+v", r)
	}
}

// A file that grows past max_bytes after its size was first seen is too_large,
// and no more than max_bytes+1 bytes are read. The file is under the limit when
// its size is observed on the descriptor, then grows through a second handle
// before ReadFile runs.
func TestReadFileBoundedOnGrowth(t *testing.T) {
	f := writeTemp(t, []byte("small"))
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() != 5 {
		t.Fatalf("size %d, want 5", st.Size())
	}
	g, err := os.OpenFile(f.Name(), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	if _, err := g.Write([]byte(strings.Repeat("a", 1<<20))); err != nil {
		t.Fatal(err)
	}
	r := ReadFile(f, 100)
	if r.Reason != ReasonTooLarge {
		t.Fatalf("%+v", r)
	}
	off, err := f.Seek(0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if off != 101 {
		t.Errorf("read %d bytes, want 101", off)
	}
}
