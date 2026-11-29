package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/boldfield/syndic/internal/mcp/jcs"
)

// Validation of a call's arguments against the tool's pinned input schema (v9
// delta, section 4, step 1), written against the standard library for a
// subset of JSON Schema 2020-12. The subset is closed: a schema is compiled
// when the tool is offered, and one that declares another dialect, uses a
// keyword outside the subset, a keyword with a value of the wrong shape, a
// reference the compiler cannot resolve to a schema position, or a reference
// cycle that consumes no instance data is not offered, with that reason. A
// call is therefore only ever validated against a schema every part of which
// this file understands, and the validator fails closed on any shape it did
// not expect. Validation is bounded in depth and in steps; arguments that
// exhaust either bound are refused.
//
// References. A $ref is a URI reference whose only supported form is a
// fragment that is a JSON pointer (RFC 6901) into this schema: "#", or "#/"
// followed by reference tokens. The raw fragment must satisfy the fragment
// grammar of RFC 3986 section 3.5 (a character outside it, an unescaped space
// for example, makes the reference invalid); it is then percent-decoded, as
// RFC 6901 section 6 requires, and a token may escape only "~" (as "~0") and
// "/" (as "~1"). The pointer must name a schema position: the root, or a value
// reached only through keywords whose values are schemas. A pointer into a
// data position (a default, a const, an example) does not resolve, since what
// it names was never checked as a schema. $id, anchors and dynamic references
// change how a reference resolves and are outside the subset.

const (
	// mcpSchemaMaxDepth bounds the nesting of schema positions in a compiled
	// schema. A pinned definition is canonical JSON of at most the
	// definition bound, so this is a guard, not a working limit.
	mcpSchemaMaxDepth = 64
	// mcpValidationMaxDepth bounds the recursion of one validation: every
	// descent into a subschema or an instance member counts.
	mcpValidationMaxDepth = 256
	// mcpValidationMaxSteps bounds the work of one validation: every schema
	// applied to an instance value, and every element compared for
	// uniqueness, counts one.
	mcpValidationMaxSteps = 1 << 17
)

// errMCPValidationBound is returned by validateMCPArguments for arguments
// that exhaust the depth or step bound.
var errMCPValidationBound = errors.New("validation bound exhausted")

// errMCPSchemaShape reports a schema value the compiler should have refused.
// It is unreachable for a compiled schema; the validator fails closed on it.
var errMCPSchemaShape = errors.New("schema has an unexpected shape")

// mcpKeywordKind is how the compiler treats a keyword of the subset.
type mcpKeywordKind int

const (
	mcpKwAnnotation mcpKeywordKind = iota + 1 // kept, asserts nothing
	mcpKwSchema                               // the value is one schema
	mcpKwSchemaList                           // the value is a non-empty array of schemas
	mcpKwSchemaMap                            // the value is an object whose members are schemas
	mcpKwAssertion                            // the value is checked by checkMCPAssertion
)

// mcpDialect2020 is the meta-schema URI of JSON Schema 2020-12, the only
// dialect a pinned input schema may declare.
const mcpDialect2020 = "https://json-schema.org/draft/2020-12/schema"

// mcpKeywords is the supported subset. Any other member of a schema object
// makes the schema unsupported.
var mcpKeywords = map[string]mcpKeywordKind{
	"$schema": mcpKwAnnotation, "$comment": mcpKwAnnotation, "title": mcpKwAnnotation,
	"description": mcpKwAnnotation, "default": mcpKwAnnotation, "examples": mcpKwAnnotation,
	"deprecated": mcpKwAnnotation, "readOnly": mcpKwAnnotation, "writeOnly": mcpKwAnnotation,
	"format": mcpKwAnnotation,

	"$defs": mcpKwSchemaMap, "definitions": mcpKwSchemaMap, "properties": mcpKwSchemaMap,

	"additionalProperties": mcpKwSchema, "items": mcpKwSchema, "not": mcpKwSchema,
	"if": mcpKwSchema, "then": mcpKwSchema, "else": mcpKwSchema,
	"contains": mcpKwSchema, "propertyNames": mcpKwSchema,

	"allOf": mcpKwSchemaList, "anyOf": mcpKwSchemaList, "oneOf": mcpKwSchemaList,
	"prefixItems": mcpKwSchemaList,

	"$ref": mcpKwAssertion, "type": mcpKwAssertion, "enum": mcpKwAssertion, "const": mcpKwAssertion,
	"required": mcpKwAssertion, "dependentRequired": mcpKwAssertion,
	"minimum": mcpKwAssertion, "maximum": mcpKwAssertion,
	"exclusiveMinimum": mcpKwAssertion, "exclusiveMaximum": mcpKwAssertion, "multipleOf": mcpKwAssertion,
	"minLength": mcpKwAssertion, "maxLength": mcpKwAssertion,
	"minItems": mcpKwAssertion, "maxItems": mcpKwAssertion, "uniqueItems": mcpKwAssertion,
	"minContains": mcpKwAssertion, "maxContains": mcpKwAssertion,
	"minProperties": mcpKwAssertion, "maxProperties": mcpKwAssertion,
}

// mcpCountKeywords take a non-negative integer.
var mcpCountKeywords = map[string]bool{
	"minLength": true, "maxLength": true, "minItems": true, "maxItems": true,
	"minContains": true, "maxContains": true, "minProperties": true, "maxProperties": true,
}

// mcpTypeNames are the type names of JSON Schema.
var mcpTypeNames = []string{"array", "boolean", "integer", "null", "number", "object", "string"}

// mcpSchema is a compiled input schema: the subset was checked over every
// schema position, and every reference resolves.
type mcpSchema struct {
	root any
	// positions holds every schema position by its pointer, the root at "".
	positions map[string]any
	// refs maps each $ref value in the schema to the pointer it names.
	refs map[string]string
}

// mcpSchemaCompiler walks one schema.
type mcpSchemaCompiler struct {
	s    *mcpSchema
	uses []mcpRefUse
}

// mcpRefUse is one $ref in the schema: where it is and what it names.
type mcpRefUse struct {
	at, raw, ptr string
}

// decodeMCPJSON decodes one JSON value with numbers kept as literals.
func decodeMCPJSON(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data after the value")
	}
	return v, nil
}

// compileMCPSchema compiles the input schema of a pinned definition, or
// returns why the schema is outside the supported subset.
func compileMCPSchema(def []byte) (*mcpSchema, error) {
	var d struct {
		InputSchema json.RawMessage `json:"inputSchema"`
	}
	if err := json.Unmarshal(def, &d); err != nil {
		return nil, fmt.Errorf("pinned definition: %w", err)
	}
	root, err := decodeMCPJSON(d.InputSchema)
	if err != nil {
		return nil, fmt.Errorf("input schema: %w", err)
	}
	if _, ok := root.(map[string]any); !ok {
		return nil, errors.New("input schema is not an object")
	}
	c := &mcpSchemaCompiler{s: &mcpSchema{root: root, positions: map[string]any{}, refs: map[string]string{}}}
	if err := c.walk(root, "", 0); err != nil {
		return nil, err
	}
	for _, u := range c.uses {
		if _, ok := c.s.positions[u.ptr]; !ok {
			return nil, fmt.Errorf("$ref %q at %s does not name a schema position", u.raw, mcpPointerLabel(u.at))
		}
		c.s.refs[u.raw] = u.ptr
	}
	if err := c.checkCycles(); err != nil {
		return nil, err
	}
	return c.s, nil
}

// mcpPointerLabel names a position for an operator-facing reason.
func mcpPointerLabel(ptr string) string {
	if ptr == "" {
		return "the root"
	}
	return "#" + ptr
}

// mcpEscapeToken writes one reference token as RFC 6901 has it.
func mcpEscapeToken(tok string) string {
	return strings.ReplaceAll(strings.ReplaceAll(tok, "~", "~0"), "/", "~1")
}

// walk checks the schema at ptr and every schema position under it.
func (c *mcpSchemaCompiler) walk(node any, ptr string, depth int) error {
	if depth > mcpSchemaMaxDepth {
		return fmt.Errorf("schema at %s is nested too deeply", mcpPointerLabel(ptr))
	}
	c.s.positions[ptr] = node
	obj, ok := node.(map[string]any)
	if !ok {
		if _, ok := node.(bool); ok {
			return nil
		}
		return fmt.Errorf("%s is %s, not a schema", mcpPointerLabel(ptr), mcpDescribe(node))
	}
	for _, k := range mcpSortedKeys(obj) {
		v := obj[k]
		at := ptr + "/" + mcpEscapeToken(k)
		kind, ok := mcpKeywords[k]
		if !ok {
			return fmt.Errorf("unsupported keyword %q at %s", k, mcpPointerLabel(ptr))
		}
		switch kind {
		case mcpKwAnnotation:
			if err := checkMCPAnnotation(k, v); err != nil {
				return fmt.Errorf("%s: %w", mcpPointerLabel(at), err)
			}
		case mcpKwSchema:
			if err := c.walk(v, at, depth+1); err != nil {
				return err
			}
		case mcpKwSchemaList:
			list, ok := v.([]any)
			if !ok || len(list) == 0 {
				return fmt.Errorf("%s is not a non-empty array of schemas", mcpPointerLabel(at))
			}
			for i, item := range list {
				if err := c.walk(item, at+"/"+strconv.Itoa(i), depth+1); err != nil {
					return err
				}
			}
		case mcpKwSchemaMap:
			m, ok := v.(map[string]any)
			if !ok {
				return fmt.Errorf("%s is not an object of schemas", mcpPointerLabel(at))
			}
			for _, name := range mcpSortedKeys(m) {
				if err := c.walk(m[name], at+"/"+mcpEscapeToken(name), depth+1); err != nil {
					return err
				}
			}
		case mcpKwAssertion:
			if err := c.checkAssertion(k, v, ptr); err != nil {
				return fmt.Errorf("%s: %w", mcpPointerLabel(at), err)
			}
		}
	}
	return nil
}

// checkMCPAnnotation checks the shape of a keyword that asserts nothing.
func checkMCPAnnotation(k string, v any) error {
	switch k {
	case "$schema":
		// The design admits JSON Schema 2020-12, declared or undeclared; a
		// schema naming another dialect is unoffered, since its keywords may
		// mean something else there.
		s, ok := v.(string)
		if !ok || strings.TrimSuffix(s, "#") != mcpDialect2020 {
			return fmt.Errorf("$schema declares %s, not JSON Schema 2020-12", mcpDescribe(v))
		}
	case "$comment", "title", "description", "format":
		if _, ok := v.(string); !ok {
			return fmt.Errorf("%s is %s, not a string", k, mcpDescribe(v))
		}
	case "deprecated", "readOnly", "writeOnly":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("%s is %s, not a boolean", k, mcpDescribe(v))
		}
	case "examples":
		if _, ok := v.([]any); !ok {
			return fmt.Errorf("examples is %s, not an array", mcpDescribe(v))
		}
	}
	return nil
}

// checkAssertion checks the shape of an asserting keyword's value.
func (c *mcpSchemaCompiler) checkAssertion(k string, v any, ptr string) error {
	switch k {
	case "$ref":
		raw, ok := v.(string)
		if !ok {
			return fmt.Errorf("$ref is %s, not a string", mcpDescribe(v))
		}
		target, err := parseMCPLocalRef(raw)
		if err != nil {
			return fmt.Errorf("$ref %q: %w", raw, err)
		}
		c.uses = append(c.uses, mcpRefUse{at: ptr, raw: raw, ptr: target})
	case "type":
		switch t := v.(type) {
		case string:
			if !slices.Contains(mcpTypeNames, t) {
				return fmt.Errorf("type %q is not a type name", t)
			}
		case []any:
			if len(t) == 0 {
				return errors.New("type is an empty array")
			}
			var seen []string
			for _, item := range t {
				s, ok := item.(string)
				if !ok || !slices.Contains(mcpTypeNames, s) {
					return fmt.Errorf("type lists %s, not a type name", mcpDescribe(item))
				}
				if slices.Contains(seen, s) {
					return fmt.Errorf("type lists %q twice", s)
				}
				seen = append(seen, s)
			}
		default:
			return fmt.Errorf("type is %s, not a type name or an array of them", mcpDescribe(v))
		}
	case "enum":
		list, ok := v.([]any)
		if !ok || len(list) == 0 {
			return fmt.Errorf("enum is %s, not a non-empty array", mcpDescribe(v))
		}
	case "const":
	case "required":
		if err := checkMCPNameList("required", v); err != nil {
			return err
		}
	case "dependentRequired":
		m, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("dependentRequired is %s, not an object", mcpDescribe(v))
		}
		for _, name := range mcpSortedKeys(m) {
			if err := checkMCPNameList("dependentRequired/"+mcpEscapeToken(name), m[name]); err != nil {
				return err
			}
		}
	case "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum":
		if _, ok := mcpRatOf(v); !ok {
			return fmt.Errorf("%s is %s, not a number", k, mcpDescribe(v))
		}
	case "multipleOf":
		r, ok := mcpRatOf(v)
		if !ok || r.Sign() <= 0 {
			return fmt.Errorf("multipleOf is %s, not a number greater than zero", mcpDescribe(v))
		}
	case "uniqueItems":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("uniqueItems is %s, not a boolean", mcpDescribe(v))
		}
	default:
		if !mcpCountKeywords[k] {
			return fmt.Errorf("%w: keyword %q", errMCPSchemaShape, k)
		}
		if _, ok := mcpCountOf(v); !ok {
			return fmt.Errorf("%s is %s, not a non-negative integer", k, mcpDescribe(v))
		}
	}
	return nil
}

// checkMCPNameList checks an array of distinct member names.
func checkMCPNameList(k string, v any) error {
	list, ok := v.([]any)
	if !ok {
		return fmt.Errorf("%s is %s, not an array of names", k, mcpDescribe(v))
	}
	var seen []string
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			return fmt.Errorf("%s lists %s, not a name", k, mcpDescribe(item))
		}
		if slices.Contains(seen, s) {
			return fmt.Errorf("%s lists %q twice", k, s)
		}
		seen = append(seen, s)
	}
	return nil
}

// parseMCPLocalRef resolves a $ref value to the pointer of the schema
// position it names, or says why it cannot.
func parseMCPLocalRef(raw string) (string, error) {
	if !strings.HasPrefix(raw, "#") {
		return "", errors.New("points outside the schema")
	}
	if err := mcpCheckFragmentGrammar(raw[1:]); err != nil {
		return "", err
	}
	frag, err := mcpPercentDecode(raw[1:])
	if err != nil {
		return "", err
	}
	if frag == "" {
		return "", nil
	}
	if frag[0] != '/' {
		return "", errors.New("a plain-name fragment is not a JSON pointer and anchors are not supported")
	}
	var ptr strings.Builder
	for _, tok := range strings.Split(frag[1:], "/") {
		decoded, err := mcpUnescapeToken(tok)
		if err != nil {
			return "", err
		}
		ptr.WriteByte('/')
		ptr.WriteString(mcpEscapeToken(decoded))
	}
	return ptr.String(), nil
}

// mcpCheckFragmentGrammar checks the raw fragment against RFC 3986 section
// 3.5: fragment = *( pchar / "/" / "?" ), where pchar is an unreserved
// character, a percent-escape, a sub-delimiter, ":" or "@". Any other byte,
// including a space, a control character, '"', "#", "<", ">", "[", "]", "\\",
// "^", "`", "{", "|", "}" or a byte outside ASCII, makes the reference
// invalid. The percent-escapes themselves are checked by mcpPercentDecode.
func mcpCheckFragmentGrammar(s string) error {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		case strings.IndexByte("-._~%!$&'()*+,;=:@/?", c) >= 0:
		default:
			return fmt.Errorf("fragment has the character %q, which RFC 3986 does not allow in a fragment", c)
		}
	}
	return nil
}

// mcpPercentDecode decodes the percent-encoding of a URI fragment strictly:
// every "%" introduces exactly two hexadecimal digits, and the result is
// UTF-8.
func mcpPercentDecode(s string) (string, error) {
	if !strings.Contains(s, "%") {
		if !utf8.ValidString(s) {
			return "", errors.New("fragment is not UTF-8")
		}
		return s, nil
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			b.WriteByte(s[i])
			continue
		}
		if i+2 >= len(s) {
			return "", errors.New("fragment has an incomplete percent-escape")
		}
		n, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
		if err != nil {
			return "", fmt.Errorf("fragment has an invalid percent-escape %q", s[i:i+3])
		}
		b.WriteByte(byte(n))
		i += 2
	}
	if !utf8.ValidString(b.String()) {
		return "", errors.New("fragment does not decode to UTF-8")
	}
	return b.String(), nil
}

// mcpUnescapeToken decodes one reference token: "~1" is "/", "~0" is "~", and
// no other use of "~" is allowed.
func mcpUnescapeToken(tok string) (string, error) {
	if !strings.Contains(tok, "~") {
		return tok, nil
	}
	var b strings.Builder
	for i := 0; i < len(tok); i++ {
		if tok[i] != '~' {
			b.WriteByte(tok[i])
			continue
		}
		if i+1 >= len(tok) {
			return "", fmt.Errorf("reference token %q ends in a bare ~", tok)
		}
		switch tok[i+1] {
		case '0':
			b.WriteByte('~')
		case '1':
			b.WriteByte('/')
		default:
			return "", fmt.Errorf("reference token %q has the escape ~%c, which is not ~0 or ~1", tok, tok[i+1])
		}
		i++
	}
	return b.String(), nil
}

// checkCycles refuses a schema in which a chain of applicators that consume
// no instance data ($ref, allOf, anyOf, oneOf, not, if, then, else) returns
// to a position it passed through. Every other descent consumes a level of
// the instance, whose nesting is bounded, so validation of a compiled schema
// always ends.
func (c *mcpSchemaCompiler) checkCycles() error {
	const (
		unseen = iota
		active
		done
	)
	state := map[string]int{}
	var visit func(ptr string) error
	visit = func(ptr string) error {
		switch state[ptr] {
		case done:
			return nil
		case active:
			return fmt.Errorf("reference cycle through %s", mcpPointerLabel(ptr))
		}
		state[ptr] = active
		if obj, ok := c.s.positions[ptr].(map[string]any); ok {
			for _, k := range mcpSortedKeys(obj) {
				switch k {
				case "$ref":
					raw, _ := obj[k].(string)
					if err := visit(c.s.refs[raw]); err != nil {
						return err
					}
				case "not", "if", "then", "else":
					if err := visit(ptr + "/" + k); err != nil {
						return err
					}
				case "allOf", "anyOf", "oneOf":
					list, _ := obj[k].([]any)
					for i := range list {
						if err := visit(ptr + "/" + k + "/" + strconv.Itoa(i)); err != nil {
							return err
						}
					}
				}
			}
		}
		state[ptr] = done
		return nil
	}
	for _, ptr := range mcpSortedKeys(c.s.positions) {
		if err := visit(ptr); err != nil {
			return err
		}
	}
	return nil
}

// mcpSortedKeys returns the keys of m in byte order, so every walk reports
// the same reason for the same schema.
func mcpSortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// mcpDescribe names a value's kind for a reason.
func mcpDescribe(v any) string {
	switch t := v.(type) {
	case string:
		return fmt.Sprintf("%q", t)
	case nil:
		return "null"
	case bool:
		return "a boolean"
	case json.Number:
		return "a number"
	case []any:
		return "an array"
	case map[string]any:
		return "an object"
	}
	return "a value"
}

// mcpMaxExponent bounds the decimal exponent of a number literal before it is
// read exactly, so no literal makes an arbitrary-precision value of
// unbounded size. Canonical JSON holds only finite doubles, whose exponents
// are within it.
const mcpMaxExponent = 400

// mcpRatOf reads a JSON number literal exactly.
func mcpRatOf(v any) (*big.Rat, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return nil, false
	}
	s := string(n)
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		exp, err := strconv.Atoi(strings.TrimPrefix(s[i+1:], "+"))
		if err != nil || exp > mcpMaxExponent || exp < -mcpMaxExponent {
			return nil, false
		}
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, false
	}
	return r, true
}

// mcpCountOf reads a non-negative integer, however the literal spells it.
func mcpCountOf(v any) (*big.Int, bool) {
	r, ok := mcpRatOf(v)
	if !ok || !r.IsInt() || r.Sign() < 0 {
		return nil, false
	}
	return new(big.Int).Set(r.Num()), true
}

// mcpInvalidError says why an instance is invalid, naming where.
type mcpInvalidError struct {
	path string
	msg  string
}

func (e *mcpInvalidError) Error() string {
	where := "the argument object"
	if e.path != "" {
		where = "argument " + e.path
	}
	return where + " " + e.msg
}

// mcpValidator validates one instance against one compiled schema.
type mcpValidator struct {
	s     *mcpSchema
	steps int
}

// validateMCPArguments validates a call's canonical arguments against the
// compiled schema. It returns nil for valid arguments, an *mcpInvalidError
// naming the failed rule, errMCPValidationBound for arguments that exhaust a
// bound, or errMCPSchemaShape (wrapped) for a schema the compiler should
// not have accepted.
func validateMCPArguments(s *mcpSchema, canon []byte) error {
	inst, err := decodeMCPJSON(canon)
	if err != nil {
		return &mcpInvalidError{msg: "is not JSON: " + err.Error()}
	}
	v := &mcpValidator{s: s}
	return v.validate(s.root, inst, "", 0)
}

func (v *mcpValidator) step() error {
	v.steps++
	if v.steps > mcpValidationMaxSteps {
		return errMCPValidationBound
	}
	return nil
}

// branch reports whether inst is valid against schema, propagating only a
// bound or shape error.
func (v *mcpValidator) branch(schema, inst any, path string, depth int) (bool, error) {
	err := v.validate(schema, inst, path, depth)
	var inv *mcpInvalidError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &inv):
		return false, nil
	}
	return false, err
}

func invalid(path, format string, args ...any) error {
	return &mcpInvalidError{path: path, msg: fmt.Sprintf(format, args...)}
}

// validate applies schema to inst at path.
func (v *mcpValidator) validate(schema, inst any, path string, depth int) error {
	if err := v.step(); err != nil {
		return err
	}
	if depth > mcpValidationMaxDepth {
		return errMCPValidationBound
	}
	obj, ok := schema.(map[string]any)
	if !ok {
		b, ok := schema.(bool)
		switch {
		case !ok:
			return fmt.Errorf("%w: %s", errMCPSchemaShape, mcpDescribe(schema))
		case !b:
			return invalid(path, "is not allowed here (the schema is false)")
		}
		return nil
	}
	for _, k := range mcpSortedKeys(obj) {
		val := obj[k]
		var err error
		switch k {
		case "$ref":
			raw, _ := val.(string)
			target, ok := v.s.positions[v.s.refs[raw]]
			if !ok {
				return fmt.Errorf("%w: unresolved $ref %q", errMCPSchemaShape, raw)
			}
			err = v.validate(target, inst, path, depth+1)
		case "type":
			err = v.checkType(val, inst, path)
		case "enum":
			err = v.checkEnum(val, inst, path)
		case "const":
			if !mcpJSONEqual(val, inst) {
				err = invalid(path, "must equal the constant value")
			}
		case "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf":
			err = v.checkNumber(k, val, inst, path)
		case "minLength", "maxLength":
			err = v.checkString(k, val, inst, path)
		case "prefixItems", "minItems", "maxItems", "uniqueItems":
			err = v.checkArray(k, val, inst, path, depth)
		case "items":
			err = v.checkItems(val, obj, inst, path, depth)
		case "contains":
			err = v.checkContains(val, obj, inst, path, depth)
		case "properties", "additionalProperties", "required", "dependentRequired",
			"minProperties", "maxProperties", "propertyNames":
			err = v.checkObject(k, val, obj, inst, path, depth)
		case "allOf", "anyOf", "oneOf", "not":
			err = v.checkCombinator(k, val, inst, path, depth)
		case "if":
			err = v.checkConditional(val, obj, inst, path, depth)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// mcpTypeOf names the JSON type of a decoded value, "integer" never.
func mcpTypeOf(inst any) string {
	switch inst.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case json.Number:
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return ""
}

func (v *mcpValidator) checkType(val, inst any, path string) error {
	var names []string
	switch t := val.(type) {
	case string:
		names = []string{t}
	case []any:
		for _, item := range t {
			s, _ := item.(string)
			names = append(names, s)
		}
	default:
		return fmt.Errorf("%w: type", errMCPSchemaShape)
	}
	actual := mcpTypeOf(inst)
	for _, name := range names {
		if name == actual {
			return nil
		}
		if name == "integer" && actual == "number" {
			if r, ok := mcpRatOf(inst); ok && r.IsInt() {
				return nil
			}
		}
	}
	return invalid(path, "must be of type %s", strings.Join(names, " or "))
}

func (v *mcpValidator) checkEnum(val, inst any, path string) error {
	list, ok := val.([]any)
	if !ok {
		return fmt.Errorf("%w: enum", errMCPSchemaShape)
	}
	for _, item := range list {
		if err := v.step(); err != nil {
			return err
		}
		if mcpJSONEqual(item, inst) {
			return nil
		}
	}
	return invalid(path, "is not one of the enumerated values")
}

func (v *mcpValidator) checkNumber(k string, val, inst any, path string) error {
	x, ok := mcpRatOf(inst)
	if !ok {
		return nil // the keyword applies to numbers only
	}
	bound, ok := mcpRatOf(val)
	if !ok {
		return fmt.Errorf("%w: %s", errMCPSchemaShape, k)
	}
	cmp := x.Cmp(bound)
	switch k {
	case "minimum":
		if cmp < 0 {
			return invalid(path, "must be at least %s", bound.RatString())
		}
	case "maximum":
		if cmp > 0 {
			return invalid(path, "must be at most %s", bound.RatString())
		}
	case "exclusiveMinimum":
		if cmp <= 0 {
			return invalid(path, "must be greater than %s", bound.RatString())
		}
	case "exclusiveMaximum":
		if cmp >= 0 {
			return invalid(path, "must be less than %s", bound.RatString())
		}
	case "multipleOf":
		if !new(big.Rat).Quo(x, bound).IsInt() {
			return invalid(path, "must be a multiple of %s", bound.RatString())
		}
	}
	return nil
}

func (v *mcpValidator) checkString(k string, val, inst any, path string) error {
	s, ok := inst.(string)
	if !ok {
		return nil
	}
	bound, ok := mcpCountOf(val)
	if !ok {
		return fmt.Errorf("%w: %s", errMCPSchemaShape, k)
	}
	n := big.NewInt(int64(utf8.RuneCountInString(s)))
	switch k {
	case "minLength":
		if n.Cmp(bound) < 0 {
			return invalid(path, "must be at least %s characters long", bound)
		}
	case "maxLength":
		if n.Cmp(bound) > 0 {
			return invalid(path, "must be at most %s characters long", bound)
		}
	}
	return nil
}

func (v *mcpValidator) checkArray(k string, val, inst any, path string, depth int) error {
	list, ok := inst.([]any)
	if !ok {
		return nil
	}
	switch k {
	case "prefixItems":
		schemas, ok := val.([]any)
		if !ok {
			return fmt.Errorf("%w: prefixItems", errMCPSchemaShape)
		}
		for i, s := range schemas {
			if i >= len(list) {
				break
			}
			if err := v.validate(s, list[i], path+"/"+strconv.Itoa(i), depth+1); err != nil {
				return err
			}
		}
	case "minItems", "maxItems":
		bound, ok := mcpCountOf(val)
		if !ok {
			return fmt.Errorf("%w: %s", errMCPSchemaShape, k)
		}
		n := big.NewInt(int64(len(list)))
		if k == "minItems" && n.Cmp(bound) < 0 {
			return invalid(path, "must have at least %s items", bound)
		}
		if k == "maxItems" && n.Cmp(bound) > 0 {
			return invalid(path, "must have at most %s items", bound)
		}
	case "uniqueItems":
		unique, ok := val.(bool)
		if !ok {
			return fmt.Errorf("%w: uniqueItems", errMCPSchemaShape)
		}
		if !unique {
			return nil
		}
		seen := make(map[string]int, len(list))
		for i, item := range list {
			if err := v.step(); err != nil {
				return err
			}
			key, err := mcpCanonicalKey(item)
			if err != nil {
				return invalid(path, "has an item with no canonical form: %v", err)
			}
			if j, dup := seen[key]; dup {
				return invalid(path, "must have unique items; items %d and %d are equal", j, i)
			}
			seen[key] = i
		}
	}
	return nil
}

// checkItems applies items to every element prefixItems does not cover.
func (v *mcpValidator) checkItems(val any, schema map[string]any, inst any, path string, depth int) error {
	list, ok := inst.([]any)
	if !ok {
		return nil
	}
	start := 0
	if prefix, ok := schema["prefixItems"].([]any); ok {
		start = len(prefix)
	}
	for i := start; i < len(list); i++ {
		if err := v.validate(val, list[i], path+"/"+strconv.Itoa(i), depth+1); err != nil {
			return err
		}
	}
	return nil
}

// checkContains counts the elements valid against contains and applies
// minContains (default 1) and maxContains.
func (v *mcpValidator) checkContains(val any, schema map[string]any, inst any, path string, depth int) error {
	list, ok := inst.([]any)
	if !ok {
		return nil
	}
	minC := big.NewInt(1)
	if raw, ok := schema["minContains"]; ok {
		if minC, ok = mcpCountOf(raw); !ok {
			return fmt.Errorf("%w: minContains", errMCPSchemaShape)
		}
	}
	var maxC *big.Int
	if raw, ok := schema["maxContains"]; ok {
		if maxC, ok = mcpCountOf(raw); !ok {
			return fmt.Errorf("%w: maxContains", errMCPSchemaShape)
		}
	}
	count := 0
	for i, item := range list {
		ok, err := v.branch(val, item, path+"/"+strconv.Itoa(i), depth+1)
		if err != nil {
			return err
		}
		if ok {
			count++
		}
	}
	n := big.NewInt(int64(count))
	if n.Cmp(minC) < 0 {
		return invalid(path, "must contain at least %s items matching the contains schema", minC)
	}
	if maxC != nil && n.Cmp(maxC) > 0 {
		return invalid(path, "must contain at most %s items matching the contains schema", maxC)
	}
	return nil
}

func (v *mcpValidator) checkObject(k string, val any, schema map[string]any, inst any, path string, depth int) error {
	obj, ok := inst.(map[string]any)
	if !ok {
		return nil
	}
	switch k {
	case "properties":
		props, ok := val.(map[string]any)
		if !ok {
			return fmt.Errorf("%w: properties", errMCPSchemaShape)
		}
		for _, name := range mcpSortedKeys(props) {
			member, present := obj[name]
			if !present {
				continue
			}
			if err := v.validate(props[name], member, path+"/"+mcpEscapeToken(name), depth+1); err != nil {
				return err
			}
		}
	case "additionalProperties":
		props, _ := schema["properties"].(map[string]any)
		for _, name := range mcpSortedKeys(obj) {
			if _, named := props[name]; named {
				continue
			}
			if err := v.validate(val, obj[name], path+"/"+mcpEscapeToken(name), depth+1); err != nil {
				var inv *mcpInvalidError
				if errors.As(err, &inv) && val == false {
					return invalid(path, "has the member %q, which the schema does not allow", name)
				}
				return err
			}
		}
	case "required":
		names, ok := val.([]any)
		if !ok {
			return fmt.Errorf("%w: required", errMCPSchemaShape)
		}
		for _, n := range names {
			name, _ := n.(string)
			if _, present := obj[name]; !present {
				return invalid(path, "is missing the required member %q", name)
			}
		}
	case "dependentRequired":
		deps, ok := val.(map[string]any)
		if !ok {
			return fmt.Errorf("%w: dependentRequired", errMCPSchemaShape)
		}
		for _, trigger := range mcpSortedKeys(deps) {
			if _, present := obj[trigger]; !present {
				continue
			}
			names, _ := deps[trigger].([]any)
			for _, n := range names {
				name, _ := n.(string)
				if _, present := obj[name]; !present {
					return invalid(path, "has %q and so must also have %q", trigger, name)
				}
			}
		}
	case "minProperties", "maxProperties":
		bound, ok := mcpCountOf(val)
		if !ok {
			return fmt.Errorf("%w: %s", errMCPSchemaShape, k)
		}
		n := big.NewInt(int64(len(obj)))
		if k == "minProperties" && n.Cmp(bound) < 0 {
			return invalid(path, "must have at least %s members", bound)
		}
		if k == "maxProperties" && n.Cmp(bound) > 0 {
			return invalid(path, "must have at most %s members", bound)
		}
	case "propertyNames":
		for _, name := range mcpSortedKeys(obj) {
			ok, err := v.branch(val, name, path+"/"+mcpEscapeToken(name), depth+1)
			if err != nil {
				return err
			}
			if !ok {
				return invalid(path, "has the member name %q, which the schema does not allow", name)
			}
		}
	}
	return nil
}

func (v *mcpValidator) checkCombinator(k string, val, inst any, path string, depth int) error {
	if k == "not" {
		ok, err := v.branch(val, inst, path, depth+1)
		if err != nil {
			return err
		}
		if ok {
			return invalid(path, "matches a schema it must not match")
		}
		return nil
	}
	list, ok := val.([]any)
	if !ok {
		return fmt.Errorf("%w: %s", errMCPSchemaShape, k)
	}
	matched := 0
	for _, s := range list {
		switch k {
		case "allOf":
			if err := v.validate(s, inst, path, depth+1); err != nil {
				return err
			}
		case "anyOf", "oneOf":
			ok, err := v.branch(s, inst, path, depth+1)
			if err != nil {
				return err
			}
			if ok {
				matched++
				if k == "anyOf" {
					return nil
				}
			}
		}
	}
	switch {
	case k == "anyOf":
		return invalid(path, "matches none of the alternatives")
	case k == "oneOf" && matched != 1:
		return invalid(path, "must match exactly one alternative, matched %d", matched)
	}
	return nil
}

func (v *mcpValidator) checkConditional(cond any, schema map[string]any, inst any, path string, depth int) error {
	ok, err := v.branch(cond, inst, path, depth+1)
	if err != nil {
		return err
	}
	branch := "else"
	if ok {
		branch = "then"
	}
	s, present := schema[branch]
	if !present {
		return nil
	}
	return v.validate(s, inst, path, depth+1)
}

// mcpJSONEqual compares two decoded JSON values as JSON Schema does: numbers
// by value, everything else structurally.
func mcpJSONEqual(a, b any) bool {
	switch x := a.(type) {
	case nil:
		return b == nil
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	case json.Number:
		xr, ok1 := mcpRatOf(x)
		yr, ok2 := mcpRatOf(b)
		return ok1 && ok2 && xr.Cmp(yr) == 0
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !mcpJSONEqual(x[i], y[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, xv := range x {
			yv, ok := y[k]
			if !ok || !mcpJSONEqual(xv, yv) {
				return false
			}
		}
		return true
	}
	return false
}

// mcpCanonicalKey is the canonical JSON of a decoded value, under which two
// equal values have one key.
func mcpCanonicalKey(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	canon, err := jcs.Canonicalize(buf.Bytes())
	if err != nil {
		return "", err
	}
	return string(canon), nil
}
