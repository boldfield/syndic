package tools

import (
	"bytes"
	"encoding/binary"
	"math/bits"
	"net/url"
	"sort"
)

// KeptRun is a maximal run of kept bytes of an answer: an offset and a length
// in the answer's bytes.
type KeptRun struct {
	Offset int
	Length int
}

// KeptRuns computes an answer's kept runs and found bytes against a corpus (v27
// delta, section 5). The runs are the maximal runs of bytes kept by any of the
// section's four rules, in ascending order. The found bytes are each distinct
// byte string that rules 2, 3 and 4 found in the corpus, in bytewise order: for
// every string those rules examined, each maximal run of its bytes covered by
// windows that occur in the corpus. The public set plays no part.
//
// The cost is linear in the answer's size A plus the corpus's size C, with a
// constant factor: building the window filter visits each corpus window once,
// every token and encoded run is examined in a fixed number of forms and
// decodings, none of them nested more than two levels, the runs within an
// encoded run are no longer than it and each is decoded once, and each
// examined string is scanned once for corpus windows. Producing the output
// adds a sort of the kept spans and of the found strings, O(n log n) in their
// number, which is at most A. It takes from about 0.2 to 1.1 seconds per MiB
// of answer by the answer's shape: from 10 to 51 seconds at 48 MiB, the
// largest answer a turn may carry for a profile whose secrets are all at least
// 17 bytes (TestKeptRunsLargestAnswerFinishesInOrdinaryTime). A shorter secret
// lets the scrub lengthen the answer past that, and the cost grows with it per
// byte.
func KeptRuns(answer []byte, corpus CanarySet) ([]KeptRun, [][]byte) {
	if len(corpus) == 0 || len(answer) == 0 {
		return []KeptRun{}, [][]byte{}
	}
	k := &keeper{corpus: corpus, found: make(map[string]struct{}), filter: newWindowFilter(corpus)}
	k.ruleWindows(answer)
	k.ruleEncodedRuns(answer)
	k.ruleTokens(answer)
	return k.result()
}

type keptSpan struct{ lo, hi int }

type keeper struct {
	corpus CanarySet
	filter windowFilter
	kept   []keptSpan
	found  map[string]struct{}
}

// windowFilter is a Bloom filter of the corpus's windows, two bits for each,
// both in one word so that a window costs one memory read. A window it rejects
// is not in the corpus; one it passes is looked up in the corpus, which
// decides. It spares the map lookup for nearly every window of an answer that
// holds none.
type windowFilter struct {
	set   []uint64
	shift uint
}

func newWindowFilter(c CanarySet) windowFilter {
	// About 32 bits per window keeps the share of false passes under 1%.
	n := max(len(c)/2, 1<<6)
	logWords := uint(bits.Len(uint(n - 1)))
	f := windowFilter{set: make([]uint64, 1<<logWords), shift: 64 - logWords}
	for w := range c {
		i, m := f.index(w[:])
		f.set[i] |= m
	}
	return f
}

func (f windowFilter) index(w []byte) (uint64, uint64) {
	a := binary.LittleEndian.Uint64(w[:8]) * 0x9e3779b97f4a7c15
	b := binary.LittleEndian.Uint64(w[8:16]) * 0xc2b2ae3d27d4eb4f
	h := (a ^ bits.RotateLeft64(b, 31)) * 0xff51afd7ed558ccd
	return h >> f.shift, 1<<(h&63) | 1<<((h>>6)&63)
}

func (f windowFilter) maybe(w []byte) bool {
	i, m := f.index(w)
	return f.set[i]&m == m
}

func (k *keeper) result() ([]KeptRun, [][]byte) {
	sort.Slice(k.kept, func(i, j int) bool { return k.kept[i].lo < k.kept[j].lo })
	runs := []KeptRun{}
	for _, s := range k.kept {
		if n := len(runs); n > 0 && s.lo <= runs[n-1].Offset+runs[n-1].Length {
			if end := s.hi - runs[n-1].Offset; end > runs[n-1].Length {
				runs[n-1].Length = end
			}
			continue
		}
		runs = append(runs, KeptRun{Offset: s.lo, Length: s.hi - s.lo})
	}
	found := make([][]byte, 0, len(k.found))
	for f := range k.found {
		found = append(found, []byte(f))
	}
	sort.Slice(found, func(i, j int) bool { return bytes.Compare(found[i], found[j]) < 0 })
	return runs, found
}

// covered returns the maximal runs of s covered by windows that occur in the
// corpus.
func (k *keeper) covered(s []byte) []keptSpan {
	var out []keptSpan
	for i := 0; i+canaryRun <= len(s); i++ {
		if !k.filter.maybe(s[i : i+canaryRun]) {
			continue
		}
		if _, ok := k.corpus[[canaryRun]byte(s[i:i+canaryRun])]; !ok {
			continue
		}
		if n := len(out); n > 0 && i <= out[n-1].hi {
			out[n-1].hi = i + canaryRun
		} else {
			out = append(out, keptSpan{i, i + canaryRun})
		}
	}
	return out
}

// examine reports whether s holds a corpus window and, if so, records its
// covered runs as found bytes.
func (k *keeper) examine(s []byte) bool {
	spans := k.covered(s)
	for _, sp := range spans {
		k.found[string(s[sp.lo:sp.hi])] = struct{}{}
	}
	return len(spans) > 0
}

// ruleWindows is rule 1: a byte in a window of the answer that occurs in the
// corpus.
func (k *keeper) ruleWindows(answer []byte) {
	k.kept = append(k.kept, k.covered(answer)...)
}

func isAnswerSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\r' || b == '\n' }

// encoding is one of the three encodings of section 5.
type encoding struct {
	// class gives each byte 1 for a byte of the alphabet, 2 for one of the
	// four whitespace bytes and 0 for any other.
	class [256]uint8
	// value is the alphabet's value of each byte of the alphabet.
	value  [256]uint8
	hex    bool
	offset int // number of decoding offsets
	// minRun is the fewest alphabet bytes that decode to a window: a run with
	// fewer has no decoding that is not dropped.
	minRun int
}

// minAnyRun is the fewest alphabet bytes of a run of any encoding that decode
// to a window: 22 for base64 and base64url, against 32 for hex. An encoded run
// of the answer is examined under all three encodings (rule 2), so it is
// pruned at this bound and not at its own encoding's.
const minAnyRun = 22

func newEncoding(alpha func(byte) bool, value func(byte) int, hex bool, offsets int) encoding {
	e := encoding{hex: hex, offset: offsets, minRun: minAnyRun}
	if hex {
		e.minRun = 2 * canaryRun
	}
	for c := 0; c < 256; c++ {
		switch {
		case alpha(byte(c)):
			e.class[c] = 1
			e.value[c] = uint8(value(byte(c)))
		case isAnswerSpace(byte(c)):
			e.class[c] = 2
		}
	}
	return e
}

func b64Value(url bool) func(byte) int {
	return func(c byte) int {
		switch {
		case c >= 'A' && c <= 'Z':
			return int(c - 'A')
		case c >= 'a' && c <= 'z':
			return int(c-'a') + 26
		case c >= '0' && c <= '9':
			return int(c-'0') + 52
		case c == '+' && !url, c == '-' && url:
			return 62
		case c == '/' && !url, c == '_' && url:
			return 63
		}
		return -1
	}
}

var encodings3 = [3]encoding{
	newEncoding(isBase64Std, b64Value(false), false, 4),
	newEncoding(isBase64URL, b64Value(true), false, 4),
	newEncoding(isHexDigit, unhex, true, 2),
}

// encodedRuns returns, for an encoding, the maximal runs of s of bytes in its
// alphabet or in the four whitespace bytes, trimmed to begin and end with an
// alphabet byte. Each is a [lo, hi) range of s. A run shorter than minRun is
// left out: the caller passes the encoding's own bound where it decodes the
// runs itself, and minAnyRun where each run is examined under every encoding.
// A run's span is no shorter than its alphabet bytes, so a run that is pruned
// has no decoding, under any encoding the bound admits, that is not dropped.
func (e *encoding) encodedRuns(s []byte, minRun int) []keptSpan {
	var out []keptSpan
	for i := 0; i < len(s); {
		if e.class[s[i]] != 1 {
			i++
			continue
		}
		lo, hi := i, i+1
		for i++; i < len(s); i++ {
			c := e.class[s[i]]
			if c == 0 {
				break
			}
			if c == 1 {
				hi = i + 1
			}
		}
		if hi-lo >= minRun {
			out = append(out, keptSpan{lo, hi})
		}
	}
	return out
}

// strip removes the four whitespace bytes.
func strip(s []byte) []byte {
	out := make([]byte, 0, len(s))
	for _, c := range s {
		if !isAnswerSpace(c) {
			out = append(out, c)
		}
	}
	return out
}

// decode returns the decoding of the whitespace-free run r at offset off, or
// nil where it is shorter than a window.
func (e *encoding) decode(r []byte, off int) []byte {
	if off >= len(r) {
		return nil
	}
	r = r[off:]
	var out []byte
	if e.hex {
		out = make([]byte, 0, len(r)/2)
		for i := 0; i+2 <= len(r); i += 2 {
			out = append(out, byte(unhex(r[i])<<4|unhex(r[i+1])))
		}
	} else {
		out = make([]byte, 0, len(r)*3/4+2)
		for i := 0; i < len(r); i += 4 {
			n := min(4, len(r)-i)
			if n == 1 {
				break
			}
			var v [4]int
			for j := 0; j < n; j++ {
				v[j] = int(e.value[r[i+j]])
			}
			out = append(out, byte(v[0]<<2|v[1]>>4))
			if n >= 3 {
				out = append(out, byte(v[1]<<4|v[2]>>2))
			}
			if n == 4 {
				out = append(out, byte(v[2]<<6|v[3]))
			}
		}
	}
	if len(out) < canaryRun {
		return nil
	}
	return out
}

// decodingsOf calls visit with every decoding of the encoded run r (already
// stripped of whitespace) that is a window or longer.
func (e *encoding) decodingsOf(r []byte, visit func([]byte)) {
	for off := 0; off < e.offset; off++ {
		if d := e.decode(r, off); d != nil {
			visit(d)
		}
	}
}

// levelOne calls visit with the decodings of every encoded run of s, of all
// three encodings.
func levelOne(s []byte, visit func([]byte)) {
	if len(s) < canaryRun {
		return
	}
	for i := range encodings3 {
		e := &encodings3[i]
		for _, sp := range e.encodedRuns(s, e.minRun) {
			e.decodingsOf(strip(s[sp.lo:sp.hi]), visit)
		}
	}
}

// decodeTwo calls visit with the decodings to two levels of s: those of its
// encoded runs and those of the encoded runs of each of them.
func decodeTwo(s []byte, visit func([]byte)) {
	levelOne(s, func(d1 []byte) {
		visit(d1)
		levelOne(d1, visit)
	})
}

// ruleEncodedRuns is rule 2. The decodings to two levels of an encoded run
// are those of its own encoded runs of all three encodings, so a run is kept
// when a run of another alphabet within it decodes to corpus bytes: a hex run
// inside a base64 run keeps the whole base64 run. For the same reason an
// outer run is pruned at minAnyRun, not at its own encoding's bound: a hex run
// too short for a hex decoding can still be long enough for a base64 one, and
// that decoding is a string of its own whose found bytes are stored.
func (k *keeper) ruleEncodedRuns(answer []byte) {
	// The runs within a run are runs of the answer itself, or substrings of
	// it, so each is examined once and its result reused: a hex run inside a
	// base64 run is also a hex run of the answer.
	memo := make(map[innerRun]bool)
	for i := range encodings3 {
		for _, sp := range encodings3[i].encodedRuns(answer, minAnyRun) {
			outer := answer[sp.lo:sp.hi]
			hit := false
			for j := range encodings3 {
				for _, in := range encodings3[j].encodedRuns(outer, encodings3[j].minRun) {
					if k.innerRunHits(memo, answer, innerRun{j, sp.lo + in.lo, sp.lo + in.hi}) {
						hit = true
					}
				}
			}
			if hit {
				k.kept = append(k.kept, sp)
			}
		}
	}
}

// innerRun is an encoded run of one encoding at [lo, hi) of the answer.
type innerRun struct{ enc, lo, hi int }

// innerRunHits reports whether a decoding of r, or a decoding of an encoded
// run of one, contains a corpus window, recording the found bytes the first
// time r is examined.
func (k *keeper) innerRunHits(memo map[innerRun]bool, answer []byte, r innerRun) bool {
	if hit, ok := memo[r]; ok {
		return hit
	}
	hit := false
	encodings3[r.enc].decodingsOf(strip(answer[r.lo:r.hi]), func(d1 []byte) {
		if k.examine(d1) {
			hit = true
		}
		levelOne(d1, func(d2 []byte) {
			if k.examine(d2) {
				hit = true
			}
		})
	})
	memo[r] = hit
	return hit
}

// ruleTokens is rules 3 and 4, token by token.
func (k *keeper) ruleTokens(answer []byte) {
	i := 0
	for i < len(answer) {
		if isAnswerSpace(answer[i]) {
			i++
			continue
		}
		j := i
		for j < len(answer) && !isAnswerSpace(answer[j]) {
			j++
		}
		// A token shorter than a window is not skipped: a form of it, such as
		// its lower case, can be longer.
		tok := answer[i:j]
		hit3 := k.tokenForms(tok)
		hit4 := k.tokenViews(tok)
		if hit3 || hit4 {
			k.kept = append(k.kept, keptSpan{i, j})
		}
		i = j
	}
}

// tokenForms is rule 3: the four forms of the token, each alone and under
// decoding to two levels. It reports whether the token is kept.
func (k *keeper) tokenForms(tok []byte) bool {
	t := string(tok)
	forms := []string{percentDecode(t), formDecode(t)}
	if q := bytes.IndexByte(tok, '?'); q >= 0 {
		forms = append(forms, percentDecode(t[:q+1])+formDecode(t[q+1:]))
	}
	forms = append(forms, string(bytes.ToLower(tok)))
	hit := false
	seen := make(map[string]struct{}, len(forms))
	for _, f := range forms {
		if _, dup := seen[f]; dup {
			continue
		}
		seen[f] = struct{}{}
		fb := []byte(f)
		if k.examine(fb) {
			hit = true
		}
		decodeTwo(fb, func(d []byte) {
			if k.examine(d) {
				hit = true
			}
		})
	}
	return hit
}

// tokenViews is rule 4: the views pre-send check 1 takes of the token as the
// URL of a fetch, each read as the check reads it. A token that does not parse
// as a URL has the views of the whole string and none of the parts.
func (k *keeper) tokenViews(tok []byte) bool {
	t := string(tok)
	var views []View
	if u, err := url.Parse(t); err == nil {
		views = urlViews(t, u)
	} else {
		views = wholeURLViews(t)
	}
	hit := false
	for _, v := range views {
		for _, r := range v.Readings() {
			if len(r) >= canaryRun && k.examine([]byte(r)) {
				hit = true
			}
		}
	}
	return hit
}
