package engine

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp/jcs"
)

// Tests of the schema subset and the validator (v9 delta, section 4, step 1).

// schemaDef wraps an input schema in a definition's bytes.
func schemaDef(schema string) []byte {
	return []byte(`{"description":"","inputSchema":` + schema + `,"name":"t"}`)
}

// compile compiles schema or fails the test.
func compile(t *testing.T, schema string) *mcpSchema {
	t.Helper()
	s, err := compileMCPSchema(schemaDef(schema))
	if err != nil {
		t.Fatalf("compile %s: %v", schema, err)
	}
	return s
}

// check validates args, as canonical JSON, against the compiled schema.
func check(t *testing.T, s *mcpSchema, args string) error {
	t.Helper()
	canon, err := jcs.Canonicalize([]byte(args))
	if err != nil {
		t.Fatalf("canonicalize %s: %v", args, err)
	}
	return validateMCPArguments(s, canon)
}

func TestMCPSchemaOutsideTheSubsetIsRefused(t *testing.T) {
	for _, tc := range []struct{ schema, want string }{
		{`{"type":"object","pattern":"^a$"}`, `unsupported keyword "pattern"`},
		{`{"type":"object","properties":{"q":{"patternProperties":{}}}}`, `unsupported keyword "patternProperties"`},
		{`{"type":"object","$id":"https://example.com/s"}`, `unsupported keyword "$id"`},
		{`{"$schema":"http://json-schema.org/draft-07/schema#","type":"object"}`, `$schema declares "http://json-schema.org/draft-07/schema#", not JSON Schema 2020-12`},
		{`{"type":"object","properties":{"q":{"$schema":"https://json-schema.org/draft/2019-09/schema"}}}`, `#/properties/q/$schema: $schema declares "https://json-schema.org/draft/2019-09/schema", not JSON Schema 2020-12`},
		{`{"type":"object","$defs":{"d":{"$schema":"https://json-schema.org/draft/2020-12/schema#x"}}}`, `not JSON Schema 2020-12`},
		{`{"$schema":1,"type":"object"}`, `$schema declares a number, not JSON Schema 2020-12`},
		{`{"type":"object","$anchor":"a"}`, `unsupported keyword "$anchor"`},
		{`{"type":"object","$dynamicRef":"#a"}`, `unsupported keyword "$dynamicRef"`},
		{`{"type":"object","x-mcp-extra":1}`, `unsupported keyword "x-mcp-extra"`},
		{`{"type":"object","additionalItems":false}`, `unsupported keyword "additionalItems"`},
		{`{"type":"object","exclusiveMinimum":true}`, `exclusiveMinimum is a boolean, not a number`},
		{`{"type":"object","properties":{"s":{"type":"string","minLength":-1}}}`, `not a non-negative integer`},
		{`{"type":"object","properties":{"s":{"type":"string","minLength":"3"}}}`, `not a non-negative integer`},
		{`{"type":"object","properties":{"s":{"type":"string","minLength":1.5}}}`, `not a non-negative integer`},
		{`{"type":"object","properties":{"s":{"type":"string","minLength":1e999}}}`, `not a non-negative integer`},
		{`{"type":"object","properties":{"n":{"multipleOf":0}}}`, `not a number greater than zero`},
		{`{"type":"object","properties":{"s":{"enum":5}}}`, `enum is a number, not a non-empty array`},
		{`{"type":"object","properties":{"s":{"enum":[]}}}`, `not a non-empty array`},
		{`{"type":"object","properties":{"s":{"allOf":7}}}`, `/properties/s/allOf is not a non-empty array of schemas`},
		{`{"type":"object","properties":{"s":{"anyOf":[]}}}`, `not a non-empty array of schemas`},
		{`{"type":"object","required":"q"}`, `required is "q", not an array of names`},
		{`{"type":"object","required":["q","q"]}`, `lists "q" twice`},
		{`{"type":"object","required":[1]}`, `not a name`},
		{`{"type":"object","dependentRequired":{"a":"b"}}`, `not an array of names`},
		{`{"type":"object","properties":{"s":{"type":"strng"}}}`, `not a type name`},
		{`{"type":"object","properties":{"s":{"type":["string","string"]}}}`, `lists "string" twice`},
		{`{"type":"object","properties":{"s":{"type":[]}}}`, `type is an empty array`},
		{`{"type":"object","properties":{"s":5}}`, `#/properties/s is a number, not a schema`},
		{`{"type":"object","properties":[]}`, `not an object of schemas`},
		{`{"type":"object","items":"string"}`, `#/items is "string", not a schema`},
		{`{"type":"object","title":5}`, `title is a number, not a string`},
		{`{"type":"object","deprecated":"yes"}`, `deprecated is "yes", not a boolean`},
		{`{"type":"object","examples":{}}`, `examples is an object, not an array`},
		{`{"type":"object","uniqueItems":"true"}`, `uniqueItems is "true", not a boolean`},
	} {
		_, err := compileMCPSchema(schemaDef(tc.schema))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v, want %q", tc.schema, err, tc.want)
		}
	}
}

// A schema may declare the 2020-12 dialect, with or without the empty
// fragment, at the root or in any subschema, and may leave it undeclared.
func TestMCPSchemaDeclaringTheSupportedDialectIsAccepted(t *testing.T) {
	for _, schema := range []string{
		`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object"}`,
		`{"$schema":"https://json-schema.org/draft/2020-12/schema#","type":"object"}`,
		`{"type":"object","properties":{"q":{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"string"}}}`,
		`{"type":"object","properties":{"$schema":{"type":"string"}}}`,
	} {
		if _, err := compileMCPSchema(schemaDef(schema)); err != nil {
			t.Errorf("%s: %v", schema, err)
		}
	}
}

// A $ref must be a JSON pointer, percent-decoded and with only the two
// escapes, that names a schema position of this schema.
func TestMCPSchemaReferencesMustNameASchemaPosition(t *testing.T) {
	for _, tc := range []struct{ schema, want string }{
		{`{"type":"object","$ref":"other.json#/x"}`, `points outside the schema`},
		{`{"type":"object","$ref":"#anchor"}`, `plain-name fragment`},
		{`{"type":"object","$ref":"#/nowhere"}`, `does not name a schema position`},
		{`{"type":"object","properties":{"q":{"$ref":"#/properties/x"}}}`, `does not name a schema position`},
		// Data positions are never schemas, whatever they hold.
		{`{"type":"object","default":{"enum":5},"$ref":"#/default"}`, `does not name a schema position`},
		{`{"type":"object","const":{"allOf":7},"$ref":"#/const"}`, `does not name a schema position`},
		{`{"type":"object","examples":[{"type":"string"}],"properties":{"q":{"$ref":"#/examples/0"}}}`, `does not name a schema position`},
		{`{"type":"object","default":{"properties":{"q":{"pattern":"^a$"}}},"$ref":"#/default"}`, `does not name a schema position`},
		// A keyword's own value is not a schema position.
		{`{"type":"object","required":["q"],"properties":{"q":{"$ref":"#/required"}}}`, `does not name a schema position`},
		{`{"type":"object","properties":{"q":{"$ref":"#/properties"}}}`, `does not name a schema position`},
		// The raw fragment must satisfy the RFC 3986 fragment grammar; a
		// forbidden character is not made acceptable by a member of that name.
		{`{"type":"object","$defs":{"a b":{"type":"string"}},"properties":{"x":{"$ref":"#/$defs/a b"}}}`, `character ' ', which RFC 3986 does not allow`},
		{`{"type":"object","$defs":{"a\"b":{"type":"string"}},"properties":{"x":{"$ref":"#/$defs/a\"b"}}}`, `character '"', which RFC 3986 does not allow`},
		{`{"type":"object","$defs":{"a#b":{"type":"string"}},"properties":{"x":{"$ref":"#/$defs/a#b"}}}`, `character '#', which RFC 3986 does not allow`},
		{`{"type":"object","$defs":{"a{b":{"type":"string"}},"properties":{"x":{"$ref":"#/$defs/a{b"}}}`, `character '{', which RFC 3986 does not allow`},
		{`{"type":"object","$defs":{"\u00e9":{"type":"string"}},"properties":{"x":{"$ref":"#/$defs/\u00e9"}}}`, `RFC 3986 does not allow`},
		{`{"type":"object","$defs":{"a\tb":{"type":"string"}},"properties":{"x":{"$ref":"#/$defs/a\tb"}}}`, `RFC 3986 does not allow`},
		// Escapes.
		{`{"type":"object","$defs":{"a b":{"type":"string"}},"properties":{"x":{"$ref":"#/$defs/a%2"}}}`, `incomplete percent-escape`},
		{`{"type":"object","$defs":{"a b":{"type":"string"}},"properties":{"x":{"$ref":"#/$defs/a%zzb"}}}`, `invalid percent-escape`},
		{`{"type":"object","$defs":{"a~2b":{"type":"string"}},"properties":{"x":{"$ref":"#/$defs/a~2b"}}}`, `escape ~2`},
		{`{"type":"object","$defs":{"a~":{"type":"string"}},"properties":{"x":{"$ref":"#/$defs/a~"}}}`, `bare ~`},
		{`{"type":"object","$defs":{"a%20b":{"type":"integer"}},"properties":{"x":{"$ref":"#/$defs/a%20b"}}}`, `does not name a schema position`},
		{`{"type":"object","$ref":"#/%C3%28"}`, `does not decode to UTF-8`},
		// Cycles that consume no instance data.
		{`{"type":"object","$defs":{"a":{"$ref":"#/$defs/a"}},"properties":{"x":{"$ref":"#/$defs/a"}}}`, `reference cycle`},
		{`{"type":"object","allOf":[{"$ref":"#"}]}`, `reference cycle`},
		{`{"type":"object","$defs":{"a":{"anyOf":[{"$ref":"#/$defs/b"}]},"b":{"not":{"$ref":"#/$defs/a"}}},"properties":{"x":{"$ref":"#/$defs/a"}}}`, `reference cycle`},
		{`{"type":"object","$defs":{"a":{"if":{"$ref":"#/$defs/a"}}},"properties":{"x":{"$ref":"#/$defs/a"}}}`, `reference cycle`},
	} {
		_, err := compileMCPSchema(schemaDef(tc.schema))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v, want %q", tc.schema, err, tc.want)
		}
	}
}

func TestMCPSchemaReferencesResolveByDecodedPointer(t *testing.T) {
	// The decoded name wins over a member literally called a%20b.
	s := compile(t, `{"type":"object","$defs":{"a b":{"type":"string"},"a%20b":{"type":"integer"}},"properties":{"x":{"$ref":"#/$defs/a%20b"}}}`)
	if err := check(t, s, `{"x":"s"}`); err != nil {
		t.Errorf("decoded ref: %v", err)
	}
	if err := check(t, s, `{"x":1}`); err == nil {
		t.Error("decoded ref accepted an integer")
	}

	// Every character the fragment grammar allows raw is accepted raw.
	s = compile(t, `{"type":"object","$defs":{"-._~!$&'()*+,;=:@?Az09":{"type":"string"}},"properties":{"x":{"$ref":"#/$defs/-._~0!$&'()*+,;=:@?Az09"}}}`)
	if err := check(t, s, `{"x":"s"}`); err != nil {
		t.Errorf("allowed raw characters: %v", err)
	}

	// ~1 is "/" and ~0 is "~".
	s = compile(t, `{"type":"object","$defs":{"a/b":{"type":"string"},"a~b":{"type":"integer"}},"properties":{"x":{"$ref":"#/$defs/a~1b"},"y":{"$ref":"#/$defs/a~0b"}}}`)
	if err := check(t, s, `{"x":"s","y":1}`); err != nil {
		t.Errorf("escaped refs: %v", err)
	}
	if err := check(t, s, `{"x":1}`); err == nil {
		t.Error("~1 ref accepted an integer")
	}
	if err := check(t, s, `{"y":"s"}`); err == nil {
		t.Error("~0 ref accepted a string")
	}

	// A member of allOf, anyOf, oneOf or prefixItems is a schema position.
	for _, schema := range []string{
		`{"type":"object","allOf":[{"type":"object"}],"properties":{"x":{"$ref":"#/allOf/0"}}}`,
		`{"type":"object","anyOf":[{"type":"object"},{"type":"string"}],"properties":{"x":{"$ref":"#/anyOf/1"}}}`,
		`{"type":"object","oneOf":[{"type":"object"}],"properties":{"x":{"$ref":"#/oneOf/0"}}}`,
		`{"type":"object","properties":{"p":{"type":"array","prefixItems":[{"type":"string"}]},"x":{"$ref":"#/properties/p/prefixItems/0"}}}`,
		`{"type":"object","properties":{"x":{"$ref":"#/properties/y/items"},"y":{"items":{"type":"string"}}}}`,
		`{"type":"object","properties":{"x":{"$ref":"#/properties/y/additionalProperties"},"y":{"additionalProperties":{"type":"string"}}}}`,
		`{"type":"object","properties":{"x":{"$ref":"#/properties/y/not"},"y":{"not":{"type":"string"}}}}`,
	} {
		if _, err := compileMCPSchema(schemaDef(schema)); err != nil {
			t.Errorf("%s: %v", schema, err)
		}
	}
	s = compile(t, `{"type":"object","anyOf":[{"type":"object"},{"type":"string"}],"properties":{"x":{"$ref":"#/anyOf/1"}}}`)
	if err := check(t, s, `{"x":1}`); err == nil {
		t.Error("ref into anyOf accepted an integer")
	}
	// The root is a position: "#" and "#/" differ.
	if _, err := compileMCPSchema(schemaDef(`{"type":"object","properties":{"x":{"$ref":"#/"}}}`)); err == nil {
		t.Error(`"#/" names the member called "", which does not exist, yet resolved`)
	}

	// A recursive schema that consumes data compiles and validates.
	s = compile(t, `{"type":"object","properties":{"t":{"$ref":"#/$defs/node"}},"$defs":{"node":{"type":"object","properties":{"kids":{"type":"array","items":{"$ref":"#/$defs/node"}}},"additionalProperties":false}}}`)
	if err := check(t, s, `{"t":{"kids":[{"kids":[]},{"kids":[{}]}]}}`); err != nil {
		t.Errorf("tree: %v", err)
	}
	if err := check(t, s, `{"t":{"kids":[{"kids":[{"leaf":1}]}]}}`); err == nil {
		t.Error("tree accepted an unknown member three levels down")
	}
}

func TestMCPSchemaValidationRules(t *testing.T) {
	for _, tc := range []struct {
		schema string
		valid  []string
		bad    []string
	}{
		{`{"type":"object","properties":{"a":true,"b":false}}`, []string{`{"a":1}`, `{}`}, []string{`{"b":1}`}},
		{`{"type":"object","properties":{"n":{"type":"integer"}}}`, []string{`{"n":2}`, `{"n":2.0}`, `{"n":1e3}`}, []string{`{"n":2.5}`, `{"n":"2"}`}},
		{`{"type":"object","properties":{"n":{"type":["string","null"]}}}`, []string{`{"n":"x"}`, `{"n":null}`}, []string{`{"n":1}`}},
		// Canonical JSON holds doubles, so bounds are compared against the
		// canonical value of each argument.
		{`{"type":"object","properties":{"n":{"type":"number","minimum":1e21,"exclusiveMaximum":1e22}}}`, []string{`{"n":1e21}`, `{"n":5e21}`, `{"n":1000000000000000000001}`}, []string{`{"n":1e20}`, `{"n":1e22}`}},
		{`{"type":"object","properties":{"n":{"exclusiveMinimum":0,"maximum":10}}}`, []string{`{"n":0.5}`, `{"n":10}`, `{"n":"not a number"}`}, []string{`{"n":0}`, `{"n":10.5}`}},
		{`{"type":"object","properties":{"n":{"multipleOf":0.01}}}`, []string{`{"n":0.03}`, `{"n":1.1}`, `{"n":-5}`}, []string{`{"n":0.015}`}},
		{`{"type":"object","properties":{"n":{"type":"integer","minimum":9223372036854775808}}}`, []string{`{"n":9223372036854775808}`, `{"n":1e19}`}, []string{`{"n":9000000000000000000}`}},
		{`{"type":"object","properties":{"s":{"type":"string","minLength":2,"maxLength":3}}}`, []string{`{"s":"ab"}`, `{"s":"héé"}`}, []string{`{"s":"a"}`, `{"s":"abcd"}`}},
		{`{"type":"object","properties":{"s":{"type":"string","minLength":9223372036854775808}}}`, nil, []string{`{"s":""}`, `{"s":"long enough? no"}`}},
		{`{"type":"object","properties":{"s":{"type":"string","maxLength":9223372036854775808}}}`, []string{`{"s":"anything"}`}, nil},
		{`{"type":"object","properties":{"e":{"enum":[1,"a",{"k":[true]}]}}}`, []string{`{"e":1.0}`, `{"e":"a"}`, `{"e":{"k":[true]}}`}, []string{`{"e":2}`, `{"e":{"k":[false]}}`}},
		{`{"type":"object","properties":{"c":{"const":{"x":[1,2]}}}}`, []string{`{"c":{"x":[1,2.0]}}`}, []string{`{"c":{"x":[2,1]}}`}},
		{`{"type":"object","properties":{"v":{"type":"array","items":{"type":"integer"},"minItems":1,"maxItems":3,"uniqueItems":true}}}`,
			[]string{`{"v":[1]}`, `{"v":[1,2,3]}`}, []string{`{"v":[]}`, `{"v":[1,2,3,4]}`, `{"v":[1,1.0]}`, `{"v":[1,"a"]}`}},
		{`{"type":"object","properties":{"v":{"type":"array","maxItems":9223372036854775808}}}`, []string{`{"v":[1,2]}`}, nil},
		{`{"type":"object","properties":{"v":{"type":"array","uniqueItems":true}}}`, []string{`{"v":[{"a":1,"b":2},{"b":2,"a":2}]}`}, []string{`{"v":[{"a":1,"b":2},{"b":2,"a":1}]}`}},
		{`{"type":"object","properties":{"v":{"prefixItems":[{"type":"string"},{"type":"integer"}],"items":{"type":"boolean"}}}}`,
			[]string{`{"v":["a"]}`, `{"v":["a",1,true,false]}`}, []string{`{"v":[1]}`, `{"v":["a","b"]}`, `{"v":["a",1,"c"]}`}},
		{`{"type":"object","properties":{"v":{"contains":{"type":"string"},"maxContains":2}}}`,
			[]string{`{"v":["a",1]}`, `{"v":["a","b"]}`}, []string{`{"v":[1,2]}`, `{"v":["a","b","c"]}`}},
		{`{"type":"object","properties":{"v":{"contains":{"type":"string"},"minContains":0}}}`, []string{`{"v":[1]}`, `{"v":[]}`}, nil},
		{`{"type":"object","properties":{"q":{"type":"string"}},"required":["q"],"additionalProperties":false}`,
			[]string{`{"q":"x"}`}, []string{`{}`, `{"q":"x","r":1}`}},
		{`{"type":"object","properties":{"q":{"type":"string"}},"additionalProperties":{"type":"integer"}}`,
			[]string{`{"q":"x","r":1}`}, []string{`{"q":"x","r":"y"}`}},
		{`{"type":"object","dependentRequired":{"a":["b","c"]}}`, []string{`{"a":1,"b":2,"c":3}`, `{"b":2}`}, []string{`{"a":1,"b":2}`}},
		{`{"type":"object","minProperties":1,"maxProperties":2}`, []string{`{"a":1}`, `{"a":1,"b":2}`}, []string{`{}`, `{"a":1,"b":2,"c":3}`}},
		{`{"type":"object","propertyNames":{"maxLength":2}}`, []string{`{"ab":1}`}, []string{`{"abc":1}`}},
		{`{"type":"object","properties":{"x":{"anyOf":[{"type":"string"},{"type":"integer","minimum":5}]}}}`,
			[]string{`{"x":"s"}`, `{"x":5}`}, []string{`{"x":4}`, `{"x":true}`}},
		// A bare minimum applies to numbers only, so a string matches it.
		{`{"type":"object","properties":{"x":{"oneOf":[{"type":"integer"},{"minimum":5}]}}}`,
			[]string{`{"x":1}`, `{"x":5.5}`, `{"x":"s"}`}, []string{`{"x":6}`, `{"x":4.5}`}},
		{`{"type":"object","properties":{"x":{"allOf":[{"type":"integer"},{"minimum":5}]}}}`, []string{`{"x":6}`}, []string{`{"x":4}`, `{"x":5.5}`}},
		{`{"type":"object","properties":{"x":{"not":{"type":"string"}}}}`, []string{`{"x":1}`}, []string{`{"x":"s"}`}},
		{`{"type":"object","if":{"required":["a"]},"then":{"required":["b"]},"else":{"required":["c"]}}`,
			[]string{`{"a":1,"b":2}`, `{"c":3}`}, []string{`{"a":1}`, `{}`}},
		{`{"type":"object","if":{"required":["a"]},"then":{"required":["b"]}}`, []string{`{"a":1,"b":2}`, `{}`}, []string{`{"a":1}`}},
		{`{"type":"object","properties":{"s":{"type":"string","format":"email","title":"t","description":"d","default":5,"examples":[1],"deprecated":true,"$comment":"c"}}}`,
			[]string{`{"s":"not an email"}`}, []string{`{"s":5}`}},
	} {
		s, err := compileMCPSchema(schemaDef(tc.schema))
		if err != nil {
			t.Errorf("%s: compile: %v", tc.schema, err)
			continue
		}
		for _, args := range tc.valid {
			if err := check(t, s, args); err != nil {
				t.Errorf("%s: %s refused: %v", tc.schema, args, err)
			}
		}
		for _, args := range tc.bad {
			err := check(t, s, args)
			var inv *mcpInvalidError
			if !errors.As(err, &inv) {
				t.Errorf("%s: %s accepted (err %v)", tc.schema, args, err)
			}
		}
	}
}

// mcpFanoutSchema is a schema that applies 8*8*8 integer checks to each
// element of v through references, so a long array exhausts the step bound
// while the arguments stay small.
func mcpFanoutSchema() string {
	refs := func(name string) string {
		return strings.TrimSuffix(strings.Repeat(`{"$ref":"#/$defs/`+name+`"},`, 8), ",")
	}
	return `{"type":"object","properties":{"v":{"type":"array","items":{"allOf":[` + refs("x") + `]}}},` +
		`"$defs":{"z":{"type":"integer"},"y":{"allOf":[` + refs("z") + `]},"x":{"allOf":[` + refs("y") + `]}}}`
}

func TestMCPSchemaValidationIsBounded(t *testing.T) {
	s := compile(t, mcpFanoutSchema())
	if err := check(t, s, `{"v":[1,2,3]}`); err != nil {
		t.Fatalf("small: %v", err)
	}
	nums := make([]string, 300)
	for i := range nums {
		nums[i] = fmt.Sprint(i)
	}
	err := check(t, s, `{"v":[`+strings.Join(nums, ",")+`]}`)
	if !errors.Is(err, errMCPValidationBound) {
		t.Fatalf("300 elements: %v, want the validation bound", err)
	}
	// Nesting beyond the canonical form's bound has no canonical form.
	deep := strings.Repeat("[", 70) + strings.Repeat("]", 70)
	if _, err := mcpCanonicalArguments([]byte(`{"v":` + deep + `}`)); err == nil {
		t.Fatal("70 levels of nesting canonicalized")
	}
}

func TestMCPCanonicalArguments(t *testing.T) {
	if got, err := mcpCanonicalArguments(nil); err != nil || string(got) != "{}" {
		t.Fatalf("empty: %q %v", got, err)
	}
	if got, err := mcpCanonicalArguments([]byte(` {"b" : 1, "a": 2.50} `)); err != nil || string(got) != `{"a":2.5,"b":1}` {
		t.Fatalf("canonical: %q %v", got, err)
	}
	for _, raw := range []string{`{"a":1,"a":2}`, `{"a":{"b":1,"b":1}}`, `[]`, `"s"`, `{"a":1} x`, `{bad`} {
		if _, err := mcpCanonicalArguments([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", raw)
		}
	}
}

// Under the legacy revision a remote session belongs to one participant for
// one turn, as does a local instance, except that a local server under
// instance = "run" is shared by everyone.
func TestMCPSessionOwner(t *testing.T) {
	remote := config.MCPServer{Transport: config.MCPTransportHTTP}
	turn := config.MCPServer{Transport: config.MCPTransportStdio, Instance: config.MCPInstanceTurn}
	run := config.MCPServer{Transport: config.MCPTransportStdio, Instance: config.MCPInstanceRun}
	for name, cfg := range map[string]config.MCPServer{"remote": remote, "local turn": turn} {
		a := mcpSessionOwner(cfg, "t1", "author")
		if a != mcpSessionOwner(cfg, "t1", "author") {
			t.Errorf("%s: one participant's calls in one turn have two owners", name)
		}
		if a == mcpSessionOwner(cfg, "t1", "reviewer") {
			t.Errorf("%s: two participants share an owner", name)
		}
		if a == mcpSessionOwner(cfg, "t2", "author") {
			t.Errorf("%s: two turns share an owner", name)
		}
		if a == mcpOwnerRun {
			t.Errorf("%s: owned by the run", name)
		}
	}
	if mcpSessionOwner(run, "t1", "author") != mcpOwnerRun || mcpSessionOwner(run, "t2", "reviewer") != mcpOwnerRun {
		t.Error("instance = run is not shared")
	}
}
