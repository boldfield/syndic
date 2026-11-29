package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"
)

// Validation of a call's arguments against a tool's pinned input schema (v9
// delta, section 4, step 1), written against the standard library for the
// subset of JSON Schema 2020-12 the definition bound allows. A tool whose
// schema uses a keyword outside the subset is not offered, so a call is only
// ever validated against a schema this file supports. Validation is bounded in
// nesting depth and in steps; arguments that exhaust either bound are refused.

const (
	// mcpValidationMaxDepth bounds the nesting of schema and instance
	// together, references included.
	mcpValidationMaxDepth = 64
	// mcpValidationMaxSteps bounds the schema nodes visited for one call.
	mcpValidationMaxSteps = 10000
)

// errMCPValidationBound is the error of a validation that passed its bound.
var errMCPValidationBound = errors.New("validation bound exhausted")

// Keywords the subset applies, and keywords it knows to carry no assertion.
// Any other keyword makes the schema unsupported.
var (
	mcpSchemaApplied = map[string]bool{
		"type": true, "enum": true, "const": true,
		"properties": true, "required": true, "additionalProperties": true,
		"minProperties": true, "maxProperties": true,
		"items": true, "minItems": true, "maxItems": true, "uniqueItems": true,
		"minLength": true, "maxLength": true,
		"minimum": true, "maximum": true, "exclusiveMinimum": true, "exclusiveMaximum": true,
		"multipleOf": true,
		"allOf":      true, "anyOf": true, "oneOf": true, "not": true,
		"$ref": true, "$defs": true,
	}
	mcpSchemaAnnotations = map[string]bool{
		"$schema": true, "$comment": true,
		"title": true, "description": true, "default": true, "examples": true,
		"deprecated": true, "readOnly": true, "writeOnly": true, "format": true,
	}
)

// decodeJSONValue decodes one JSON value, numbers kept as json.Number.
func decodeJSONValue(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// checkMCPSchema reports why the input schema in a pinned definition uses
// more than the supported subset, or nil. def is the definition's bytes.
func checkMCPSchema(def []byte) error {
	var d struct {
		InputSchema json.RawMessage `json:"inputSchema"`
	}
	if err := json.Unmarshal(def, &d); err != nil {
		return fmt.Errorf("pinned definition: %w", err)
	}
	schema, err := decodeJSONValue(d.InputSchema)
	if err != nil {
		return fmt.Errorf("input schema: %w", err)
	}
	root, ok := schema.(map[string]any)
	if !ok {
		return errors.New("input schema is not an object")
	}
	return checkSchemaNode(root, root, 0)
}

// checkSchemaNode walks the schema positions of node.
func checkSchemaNode(root map[string]any, node any, depth int) error {
	if depth > mcpValidationMaxDepth {
		return errors.New("schema nested too deeply")
	}
	switch n := node.(type) {
	case bool:
		return nil
	case map[string]any:
		keys := sortedKeys(n)
		for _, k := range keys {
			if !mcpSchemaApplied[k] && !mcpSchemaAnnotations[k] {
				return fmt.Errorf("unsupported keyword %q", k)
			}
		}
		for _, k := range keys {
			v := n[k]
			switch k {
			case "type":
				if !validTypeKeyword(v) {
					return errors.New(`"type" is not a type name or a list of them`)
				}
			case "properties", "$defs":
				m, ok := v.(map[string]any)
				if !ok {
					return fmt.Errorf("%q is not an object", k)
				}
				for _, name := range sortedKeys(m) {
					if err := checkSchemaNode(root, m[name], depth+1); err != nil {
						return err
					}
				}
			case "additionalProperties", "items", "not":
				if err := checkSchemaNode(root, v, depth+1); err != nil {
					return err
				}
			case "allOf", "anyOf", "oneOf":
				list, ok := v.([]any)
				if !ok || len(list) == 0 {
					return fmt.Errorf("%q is not a non-empty list", k)
				}
				for _, s := range list {
					if err := checkSchemaNode(root, s, depth+1); err != nil {
						return err
					}
				}
			case "$ref":
				ref, _ := v.(string)
				if _, err := resolveLocalRef(root, ref); err != nil {
					return err
				}
			case "required":
				list, ok := v.([]any)
				if !ok {
					return errors.New(`"required" is not a list`)
				}
				for _, name := range list {
					if _, ok := name.(string); !ok {
						return errors.New(`"required" names a non-string`)
					}
				}
			case "enum":
				if _, ok := v.([]any); !ok {
					return errors.New(`"enum" is not a list`)
				}
			case "uniqueItems":
				if _, ok := v.(bool); !ok {
					return errors.New(`"uniqueItems" is not a boolean`)
				}
			case "minProperties", "maxProperties", "minItems", "maxItems", "minLength", "maxLength":
				if n, ok := numberOf(v); !ok || !n.IsInt() || n.Sign() < 0 {
					return fmt.Errorf("%q is not a non-negative integer", k)
				}
			case "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum":
				if _, ok := numberOf(v); !ok {
					return fmt.Errorf("%q is not a number", k)
				}
			case "multipleOf":
				if n, ok := numberOf(v); !ok || n.Sign() <= 0 {
					return errors.New(`"multipleOf" is not a positive number`)
				}
			}
		}
		return nil
	}
	return errors.New("a schema is neither an object nor a boolean")
}

func validTypeKeyword(v any) bool {
	valid := func(s any) bool {
		name, _ := s.(string)
		switch name {
		case "null", "boolean", "object", "array", "number", "string", "integer":
			return true
		}
		return false
	}
	if list, ok := v.([]any); ok {
		if len(list) == 0 {
			return false
		}
		for _, t := range list {
			if !valid(t) {
				return false
			}
		}
		return true
	}
	return valid(v)
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// resolveLocalRef follows a reference that begins with "#" as a JSON pointer
// into the schema; nothing is fetched. The fragment is percent-decoded before
// it is read as a pointer (RFC 6901, section 6), and a malformed escape does
// not resolve. The pointer may only pass through schema positions (a member
// of "$defs" or "properties", an element of "allOf", "anyOf" or "oneOf",
// "additionalProperties", "items" or "not"), which are the positions
// checkMCPSchema checks: a pointer into an annotation such as "default" names
// a value that was never checked as a schema, and does not resolve.
func resolveLocalRef(root map[string]any, ref string) (any, error) {
	if !strings.HasPrefix(ref, "#") {
		return nil, fmt.Errorf("unsupported reference %q", ref)
	}
	pointer, err := url.PathUnescape(ref[1:])
	if err != nil {
		return nil, fmt.Errorf("reference %q is not a valid fragment", ref)
	}
	var cur any = root
	if pointer == "" {
		return cur, nil
	}
	if !strings.HasPrefix(pointer, "/") {
		return nil, fmt.Errorf("unsupported reference %q", ref)
	}
	// Where cur is: at a schema, at the object of named schemas under
	// "$defs" or "properties", or at the list of schemas under a combinator.
	const (
		atSchema = iota
		atNamed
		atList
	)
	at := atSchema
	for _, part := range strings.Split(pointer[1:], "/") {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		var next any
		switch at {
		case atSchema:
			c, ok := cur.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("reference %q does not resolve", ref)
			}
			switch part {
			case "$defs", "properties":
				at = atNamed
			case "allOf", "anyOf", "oneOf":
				at = atList
			case "additionalProperties", "items", "not":
			default:
				return nil, fmt.Errorf("reference %q passes through %q, which is not a schema position", ref, part)
			}
			if next, ok = c[part]; !ok {
				return nil, fmt.Errorf("reference %q does not resolve", ref)
			}
		case atNamed:
			c, ok := cur.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("reference %q does not resolve", ref)
			}
			if next, ok = c[part]; !ok {
				return nil, fmt.Errorf("reference %q does not resolve", ref)
			}
			at = atSchema
		case atList:
			list, ok := cur.([]any)
			i, valid := arrayIndex(part)
			if !ok || !valid || i >= len(list) {
				return nil, fmt.Errorf("reference %q does not resolve", ref)
			}
			next = list[i]
			at = atSchema
		}
		cur = next
	}
	if at == atSchema {
		switch cur.(type) {
		case map[string]any, bool:
			return cur, nil
		}
	}
	return nil, fmt.Errorf("reference %q does not name a schema", ref)
}

// arrayIndex reads a JSON pointer array index: "0", or digits without a
// leading zero (RFC 6901, section 4).
func arrayIndex(s string) (int, bool) {
	if s == "" || len(s) > 9 || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	n := 0
	for _, c := range []byte(s) {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

// numberOf reads a JSON number exactly.
func numberOf(v any) (*big.Rat, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return nil, false
	}
	r, ok := new(big.Rat).SetString(n.String())
	return r, ok
}

// mcpValidator validates one instance against a supported schema.
type mcpValidator struct {
	root  map[string]any
	steps int
}

// validateMCPArguments validates canonical arguments, a JSON object, against
// the input schema of the pinned definition def. The schema must have passed
// checkMCPSchema. A refusal that is the validation bound wraps
// errMCPValidationBound.
func validateMCPArguments(def, args []byte) error {
	var d struct {
		InputSchema json.RawMessage `json:"inputSchema"`
	}
	if err := json.Unmarshal(def, &d); err != nil {
		return fmt.Errorf("pinned definition: %w", err)
	}
	schema, err := decodeJSONValue(d.InputSchema)
	if err != nil {
		return fmt.Errorf("input schema: %w", err)
	}
	root, ok := schema.(map[string]any)
	if !ok {
		return errors.New("input schema is not an object")
	}
	inst, err := decodeJSONValue(args)
	if err != nil {
		return fmt.Errorf("arguments: %w", err)
	}
	v := &mcpValidator{root: root}
	return v.validate(root, inst, "$", 0)
}

func (v *mcpValidator) validate(schema, inst any, path string, depth int) error {
	if v.steps++; v.steps > mcpValidationMaxSteps || depth > mcpValidationMaxDepth {
		return errMCPValidationBound
	}
	switch s := schema.(type) {
	case bool:
		if !s {
			return fmt.Errorf("%s: no value is allowed here", path)
		}
		return nil
	case map[string]any:
		return v.validateObject(s, inst, path, depth)
	}
	return fmt.Errorf("%s: not a schema", path)
}

func (v *mcpValidator) validateObject(s map[string]any, inst any, path string, depth int) error {
	for _, k := range sortedKeys(s) {
		kw := s[k]
		switch k {
		case "$ref":
			ref, _ := kw.(string)
			target, err := resolveLocalRef(v.root, ref)
			if err != nil {
				return fmt.Errorf("%s: %v", path, err)
			}
			if err := v.validate(target, inst, path, depth+1); err != nil {
				return err
			}
		case "type":
			if !instanceHasType(kw, inst) {
				return fmt.Errorf("%s: must be of type %s, got %s", path, typeText(kw), jsonKind(inst))
			}
		case "enum":
			list, isList := kw.([]any)
			if !isList {
				return fmt.Errorf("%s: %q is not a list", path, k)
			}
			ok := false
			for _, e := range list {
				if jsonEqual(e, inst) {
					ok = true
					break
				}
			}
			if !ok {
				return fmt.Errorf("%s: is not one of the allowed values", path)
			}
		case "const":
			if !jsonEqual(kw, inst) {
				return fmt.Errorf("%s: is not the required value", path)
			}
		case "allOf":
			list, ok := kw.([]any)
			if !ok {
				return fmt.Errorf("%s: %q is not a list", path, k)
			}
			for _, sub := range list {
				if err := v.validate(sub, inst, path, depth+1); err != nil {
					return err
				}
			}
		case "anyOf", "oneOf":
			list, ok := kw.([]any)
			if !ok {
				return fmt.Errorf("%s: %q is not a list", path, k)
			}
			matched := 0
			for _, sub := range list {
				err := v.validate(sub, inst, path, depth+1)
				if errors.Is(err, errMCPValidationBound) {
					return err
				}
				if err == nil {
					matched++
				}
			}
			if k == "anyOf" && matched == 0 {
				return fmt.Errorf("%s: matches none of the schemas in anyOf", path)
			}
			if k == "oneOf" && matched != 1 {
				return fmt.Errorf("%s: matches %d of the schemas in oneOf, want exactly one", path, matched)
			}
		case "not":
			err := v.validate(kw, inst, path, depth+1)
			if errors.Is(err, errMCPValidationBound) {
				return err
			}
			if err == nil {
				return fmt.Errorf("%s: matches a schema it must not match", path)
			}
		}
	}
	switch i := inst.(type) {
	case map[string]any:
		return v.validateMembers(s, i, path, depth)
	case []any:
		return v.validateItems(s, i, path, depth)
	case string:
		n := utf8.RuneCountInString(i)
		if m, ok := intKeyword(s, "minLength"); ok && countCmp(n, m) < 0 {
			return fmt.Errorf("%s: shorter than %d characters", path, m)
		}
		if m, ok := intKeyword(s, "maxLength"); ok && countCmp(n, m) > 0 {
			return fmt.Errorf("%s: longer than %d characters", path, m)
		}
	case json.Number:
		return validateNumber(s, i, path)
	}
	return nil
}

func (v *mcpValidator) validateMembers(s map[string]any, obj map[string]any, path string, depth int) error {
	if list, ok := s["required"].([]any); ok {
		for _, name := range list {
			member, isString := name.(string)
			if !isString {
				return fmt.Errorf("%s: \"required\" names a non-string", path)
			}
			if _, ok := obj[member]; !ok {
				return fmt.Errorf("%s: missing required member %q", path, name)
			}
		}
	}
	if m, ok := intKeyword(s, "minProperties"); ok && countCmp(len(obj), m) < 0 {
		return fmt.Errorf("%s: fewer than %d members", path, m)
	}
	if m, ok := intKeyword(s, "maxProperties"); ok && countCmp(len(obj), m) > 0 {
		return fmt.Errorf("%s: more than %d members", path, m)
	}
	props, _ := s["properties"].(map[string]any)
	for _, name := range sortedKeys(obj) {
		sub, declared := props[name]
		if !declared {
			var ok bool
			if sub, ok = s["additionalProperties"]; !ok {
				continue
			}
		}
		if err := v.validate(sub, obj[name], path+"."+name, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func (v *mcpValidator) validateItems(s map[string]any, arr []any, path string, depth int) error {
	if m, ok := intKeyword(s, "minItems"); ok && countCmp(len(arr), m) < 0 {
		return fmt.Errorf("%s: fewer than %d items", path, m)
	}
	if m, ok := intKeyword(s, "maxItems"); ok && countCmp(len(arr), m) > 0 {
		return fmt.Errorf("%s: more than %d items", path, m)
	}
	if sub, ok := s["items"]; ok {
		for idx, item := range arr {
			if err := v.validate(sub, item, fmt.Sprintf("%s[%d]", path, idx), depth+1); err != nil {
				return err
			}
		}
	}
	if u, _ := s["uniqueItems"].(bool); u {
		for a := range arr {
			for b := a + 1; b < len(arr); b++ {
				if v.steps++; v.steps > mcpValidationMaxSteps {
					return errMCPValidationBound
				}
				if jsonEqual(arr[a], arr[b]) {
					return fmt.Errorf("%s: items %d and %d are equal", path, a, b)
				}
			}
		}
	}
	return nil
}

func validateNumber(s map[string]any, n json.Number, path string) error {
	x, ok := numberOf(n)
	if !ok {
		return fmt.Errorf("%s: not a number", path)
	}
	cmp := func(kw string, bad func(c int) bool, what string) error {
		if b, ok := numberOf(s[kw]); ok && bad(x.Cmp(b)) {
			return fmt.Errorf("%s: %s %s", path, what, b.RatString())
		}
		return nil
	}
	if err := cmp("minimum", func(c int) bool { return c < 0 }, "is less than"); err != nil {
		return err
	}
	if err := cmp("maximum", func(c int) bool { return c > 0 }, "is greater than"); err != nil {
		return err
	}
	if err := cmp("exclusiveMinimum", func(c int) bool { return c <= 0 }, "is not greater than"); err != nil {
		return err
	}
	if err := cmp("exclusiveMaximum", func(c int) bool { return c >= 0 }, "is not less than"); err != nil {
		return err
	}
	if m, ok := numberOf(s["multipleOf"]); ok && !new(big.Rat).Quo(x, m).IsInt() {
		return fmt.Errorf("%s: is not a multiple of %s", path, m.RatString())
	}
	return nil
}

// intKeyword reads a non-negative integer keyword. The value is kept
// arbitrary-precision: a bound wider than int64 still constrains.
func intKeyword(s map[string]any, kw string) (*big.Int, bool) {
	n, ok := numberOf(s[kw])
	if !ok || !n.IsInt() || n.Sign() < 0 {
		return nil, false
	}
	return n.Num(), true
}

// countCmp compares a length or count with an integer keyword's value
// without narrowing it.
func countCmp(n int, m *big.Int) int {
	return big.NewInt(int64(n)).Cmp(m)
}

func jsonKind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	}
	return "number"
}

func typeText(kw any) string {
	if list, ok := kw.([]any); ok {
		names := make([]string, 0, len(list))
		for _, t := range list {
			names = append(names, fmt.Sprint(t))
		}
		return strings.Join(names, " or ")
	}
	return fmt.Sprint(kw)
}

func instanceHasType(kw, inst any) bool {
	match := func(t any) bool {
		name, _ := t.(string)
		kind := jsonKind(inst)
		switch name {
		case "integer":
			n, ok := numberOf(inst)
			return ok && n.IsInt()
		default:
			return name == kind
		}
	}
	if list, ok := kw.([]any); ok {
		for _, t := range list {
			if match(t) {
				return true
			}
		}
		return false
	}
	return match(kw)
}

// jsonEqual compares two decoded JSON values; numbers compare by value.
func jsonEqual(a, b any) bool {
	switch x := a.(type) {
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		rx, ok1 := numberOf(x)
		ry, ok2 := numberOf(y)
		return ok1 && ok2 && rx.Cmp(ry) == 0
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, xv := range x {
			yv, ok := y[k]
			if !ok || !jsonEqual(xv, yv) {
				return false
			}
		}
		return true
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !jsonEqual(x[i], y[i]) {
				return false
			}
		}
		return true
	}
	return a == b
}
