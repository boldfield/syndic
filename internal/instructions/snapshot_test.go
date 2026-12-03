package instructions

import (
	"reflect"
	"strings"
	"testing"
)

func sampleEntries() []Entry {
	return []Entry{
		SentEntry(KindUser, "", []byte("user text\n"), ""),
		SentEntry(KindWorkspace, "AGENTS.md", []byte("rules\n"), "acc-1"),
		{Kind: KindWorkspace, Name: "NOTES", State: StateAbsent, Detail: AbsentMissing},
		{Kind: KindWorkspace, Name: "CHANGED", State: StateWithheld, Detail: ReasonChanged},
	}
}

func mustHash(t *testing.T, entries []Entry) string {
	t.Helper()
	doc, err := SnapshotBytes(entries)
	if err != nil {
		t.Fatal(err)
	}
	return InstructionsHash(doc)
}

func TestSnapshotParsesBackToItsSources(t *testing.T) {
	in := sampleEntries()
	doc, err := SnapshotBytes(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(doc), "syndic-instructions/v1\nkind 4\nuser\nname 0\n\nstate 4\nsent\n") {
		t.Fatalf("unexpected document start: %q", doc)
	}
	out, err := ParseSnapshot(doc)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("parsed %+v, want %+v", out, in)
	}
}

func TestSnapshotEmptyValues(t *testing.T) {
	doc, err := SnapshotBytes([]Entry{{Kind: KindUser, State: StateAbsent, Detail: AbsentEmpty}})
	if err != nil {
		t.Fatal(err)
	}
	want := "syndic-instructions/v1\nkind 4\nuser\nname 0\n\nstate 6\nabsent\ndetail 5\nempty\nsha256 0\n\nlength 0\n\nacceptance 0\n\n"
	if string(doc) != want {
		t.Fatalf("got %q, want %q", doc, want)
	}
}

func TestSnapshotHashDiffers(t *testing.T) {
	base := mustHash(t, []Entry{SentEntry(KindWorkspace, "AGENTS.md", []byte("a"), "acc-1")})
	cases := map[string][]Entry{
		"source bytes":  {SentEntry(KindWorkspace, "AGENTS.md", []byte("b"), "acc-1")},
		"acceptance id": {SentEntry(KindWorkspace, "AGENTS.md", []byte("a"), "acc-2")},
		"name":          {SentEntry(KindWorkspace, "OTHER.md", []byte("a"), "acc-1")},
	}
	for name, e := range cases {
		if mustHash(t, e) == base {
			t.Errorf("%s: hash did not change", name)
		}
	}
	// Only the kind and name differ: state and detail are the same and a
	// withheld source carries no hash, length or acceptance.
	user := mustHash(t, []Entry{{Kind: KindUser, State: StateWithheld, Detail: ReasonSymlink}})
	named := mustHash(t, []Entry{{Kind: KindWorkspace, Name: "user", State: StateWithheld, Detail: ReasonSymlink}})
	if user == named {
		t.Error("the user source and a workspace file named user hash alike")
	}
	first, second := mustHash(t, sampleEntries()), mustHash(t, sampleEntries())
	if first != second {
		t.Error("hash is not deterministic")
	}
}

func TestSnapshotOrderMatters(t *testing.T) {
	a := SentEntry(KindWorkspace, "A", []byte("x"), "1")
	b := SentEntry(KindWorkspace, "B", []byte("x"), "2")
	if mustHash(t, []Entry{a, b}) == mustHash(t, []Entry{b, a}) {
		t.Error("source order does not affect the hash")
	}
}

func TestAnySent(t *testing.T) {
	if AnySent(nil) {
		t.Error("no sources is not sent")
	}
	none := []Entry{{Kind: KindUser, State: StateAbsent, Detail: AbsentMissing}}
	if AnySent(none) {
		t.Error("an absent source is not sent")
	}
	if !AnySent(sampleEntries()) {
		t.Error("a sent source was not seen")
	}
}

func TestSnapshotRefusesInvalidEntries(t *testing.T) {
	good := strings.Repeat("a", 64)
	bad := []Entry{
		{Kind: "other", State: StateAbsent, Detail: AbsentMissing},
		{Kind: KindUser, Name: "x", State: StateAbsent, Detail: AbsentMissing},
		{Kind: KindWorkspace, Name: "a/b", State: StateAbsent, Detail: AbsentMissing},
		{Kind: KindUser, State: StateAbsent, Detail: AbsentNoWorkspace},
		{Kind: KindUser, State: StateWithheld, Detail: ReasonNotAccepted},
		{Kind: KindWorkspace, Name: "a", State: StateWithheld, Detail: ReasonExposed},
		{Kind: KindWorkspace, Name: "a", State: StateWithheld, Detail: "bogus"},
		{Kind: KindWorkspace, Name: "a", State: StateAbsent, Detail: AbsentEmpty, SHA256: good},
		{Kind: KindWorkspace, Name: "a", State: StateSent, SHA256: good, Length: 1},
		{Kind: KindWorkspace, Name: "a", State: StateSent, SHA256: "ABC", Length: 1, Acceptance: "1"},
		{Kind: KindUser, State: StateSent, SHA256: good, Length: 1, Acceptance: "1"},
		{Kind: KindUser, State: StateSent, Detail: "x", SHA256: good},
		{Kind: KindUser, State: StateSent, SHA256: good, Length: 0},
		{Kind: KindUser, State: "other"},
	}
	for i, e := range bad {
		if _, err := SnapshotBytes([]Entry{e}); err == nil {
			t.Errorf("entry %d accepted: %+v", i, e)
		}
	}
}

func TestParseSnapshotRefusesNonCanonical(t *testing.T) {
	doc, err := SnapshotBytes(sampleEntries())
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"wrong preamble": strings.Replace(string(doc), "v1", "v2", 1),
		"truncated":      string(doc[:len(doc)-3]),
		"half a source":  string(doc[:len(SnapshotPreamble)+len("kind 4\nuser\n")]),
		"reordered":      strings.Replace(string(doc), "kind 4\nuser\nname 0\n", "name 0\n\nkind 4\nuser\n", 1),
		"leading zero":   strings.Replace(string(doc), "length 2\n10\n", "length 3\n010\n", 1),
		"trailing bytes": string(doc) + "x",
	}
	for name, d := range cases {
		if _, err := ParseSnapshot([]byte(d)); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}
