package mcp

// This file writes and parses the effects document, whose SHA-256 the
// candidate's `effects` line carries (v9 delta, section 5, "Binding").

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/boldfield/syndic/internal/history"
)

// EffectsHeader is the first line of the effects document.
const EffectsHeader = "syndic-effects/v1"

var argumentsHashPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

// Effect is one staged effect as the effects document records it.
type Effect struct {
	ID              string
	Server          string
	Identity        string
	Tool            string
	Pin             string
	ArgumentsSHA256 string
}

// Validate refuses an effect that cannot be written back unchanged: a server
// or tool name outside the configuration patterns (which excludes a line
// feed), a field with a line feed, or an empty field.
func (e Effect) Validate() error {
	if err := validateTool(Tool{Server: e.Server, Tool: e.Tool}); err != nil {
		return err
	}
	for _, f := range []struct{ name, value string }{
		{"effect", e.ID}, {"identity", e.Identity}, {"pin", e.Pin},
	} {
		if f.value == "" {
			return fmt.Errorf("mcp: effect %s must be non-empty", f.name)
		}
		if strings.ContainsAny(f.value, "\n\r") {
			return fmt.Errorf("mcp: effect %s must not contain a line feed or carriage return", f.name)
		}
	}
	if !argumentsHashPattern.MatchString(e.ArgumentsSHA256) {
		return fmt.Errorf("mcp: effect arguments_sha256 must be 64 lowercase hex characters, got %q", e.ArgumentsSHA256)
	}
	return nil
}

// EffectsDocument returns the effects document for the staged effects, in
// order. An effect that fails Validate is refused.
func EffectsDocument(effects []Effect) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(EffectsHeader + "\n")
	for i, e := range effects {
		if err := e.Validate(); err != nil {
			return nil, fmt.Errorf("effect %d: %w", i, err)
		}
		history.WriteField(&buf, "effect", []byte(e.ID))
		history.WriteField(&buf, "server", []byte(e.Server))
		history.WriteField(&buf, "identity", []byte(e.Identity))
		history.WriteField(&buf, "tool", []byte(e.Tool))
		history.WriteField(&buf, "pin", []byte(e.Pin))
		history.WriteField(&buf, "arguments", []byte(e.ArgumentsSHA256))
	}
	return buf.Bytes(), nil
}

// EffectsHash is the lowercase hex SHA-256 of the effects document, or the
// empty string when nothing is staged, which the candidate writes as none.
func EffectsHash(effects []Effect) (string, error) {
	if len(effects) == 0 {
		return "", nil
	}
	doc, err := EffectsDocument(effects)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(doc)
	return hex.EncodeToString(sum[:]), nil
}

var effectFieldOrder = []string{"effect", "server", "identity", "tool", "pin", "arguments"}

// ParseEffects parses an effects document strictly and returns its list. A
// document that EffectsDocument would not write is refused.
func ParseEffects(doc []byte) ([]Effect, error) {
	rest, ok := bytes.CutPrefix(doc, []byte(EffectsHeader+"\n"))
	if !ok {
		return nil, errors.New("mcp: effects document lacks the syndic-effects/v1 header")
	}
	var out []Effect
	for len(rest) > 0 {
		var vals [6]string
		for i, want := range effectFieldOrder {
			name, content, next, err := readEffectField(rest)
			if err != nil {
				return nil, fmt.Errorf("mcp: effect %d: %w", len(out), err)
			}
			if name != want {
				return nil, fmt.Errorf("mcp: effect %d: expected field %s, found %s", len(out), want, name)
			}
			vals[i] = string(content)
			rest = rest[next:]
		}
		e := Effect{ID: vals[0], Server: vals[1], Identity: vals[2], Tool: vals[3], Pin: vals[4], ArgumentsSHA256: vals[5]}
		if err := e.Validate(); err != nil {
			return nil, fmt.Errorf("effect %d: %w", len(out), err)
		}
		out = append(out, e)
	}
	return out, nil
}

// readEffectField parses one `<name> <length>\n<bytes>\n` field at the start
// of b and returns the offset after it.
func readEffectField(b []byte) (name string, content []byte, next int, err error) {
	nl := bytes.IndexByte(b, '\n')
	if nl < 0 {
		return "", nil, 0, errors.New("unexpected EOF in field header")
	}
	name, lenStr, ok := strings.Cut(string(b[:nl]), " ")
	if !ok || name == "" {
		return "", nil, 0, fmt.Errorf("invalid field header %q", b[:nl])
	}
	if lenStr == "" || (len(lenStr) > 1 && lenStr[0] == '0') {
		return "", nil, 0, fmt.Errorf("non-canonical length %q", lenStr)
	}
	for _, c := range lenStr {
		if c < '0' || c > '9' {
			return "", nil, 0, fmt.Errorf("non-canonical length %q", lenStr)
		}
	}
	n, err := strconv.Atoi(lenStr)
	if err != nil {
		return "", nil, 0, fmt.Errorf("invalid length %q: %w", lenStr, err)
	}
	start := nl + 1
	if n > len(b)-start-1 {
		return "", nil, 0, fmt.Errorf("field %s: unexpected EOF", name)
	}
	if b[start+n] != '\n' {
		return "", nil, 0, fmt.Errorf("field %s: missing trailing newline", name)
	}
	return name, b[start : start+n], start + n + 1, nil
}
