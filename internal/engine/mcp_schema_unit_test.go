package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/mcp"
)

func schemaDef(schema string) []byte {
	return []byte(`{"description":"","inputSchema":` + schema + `,"name":"t"}`)
}

// A schema using a keyword outside the supported subset makes its tool
// unoffered, with that reason.
func TestMCPSchemaOutsideTheSubsetIsUnoffered(t *testing.T) {
	for _, s := range []string{
		`{"type":"object","patternProperties":{"^a":{}}}`,
		`{"type":"object","properties":{"a":{"type":"string","pattern":"^a"}}}`,
		`{"type":"object","properties":{"a":{"if":{}}}}`,
		`{"type":"object","$ref":"#/$defs/missing"}`,
		`{"type":"object","$defs":{"x":{"type":"integer"}},"properties":{"a":{"$id":"urn:n","$defs":{"x":{"type":"string"}},"$ref":"#/$defs/x"}}}`,
	} {
		if err := checkMCPSchema(schemaDef(s)); err == nil {
			t.Errorf("%s: supported", s)
		}
	}
	for _, s := range []string{
		`{"type":"object","properties":{"a":{"type":["string","null"],"description":"x","minLength":1}},"required":["a"],"additionalProperties":false}`,
		`{"type":"object","$defs":{"n":{"type":"integer","minimum":0}},"properties":{"a":{"$ref":"#/$defs/n"}}}`,
	} {
		if err := checkMCPSchema(schemaDef(s)); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}

	roster := &config.Roster{MCP: &config.MCPConfig{Servers: map[string]config.MCPServer{
		"docs": {Transport: config.MCPTransportHTTP, Tools: map[string]string{"odd": config.MCPClassRead}},
	}}}
	raw := `{"name":"odd","inputSchema":{"type":"object","patternProperties":{}}}`
	d, err := mcp.BuildDefinition([]byte(raw), 0)
	if err != nil {
		t.Fatal(err)
	}
	snap, _, err := mcp.Load(t.TempDir() + "/none.json")
	if err != nil {
		t.Fatal(err)
	}
	if snap, err = snap.Set("docs", d); err != nil {
		t.Fatal(err)
	}
	listing, err := mcp.ListTools(func(string) (json.RawMessage, error) {
		return json.RawMessage(`{"tools":[` + raw + `]}`), nil
	}, mcp.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	results := map[string]mcpListResult{"docs": {listed: MCPListed{Listing: listing, Revision: "2026-07-28"}}}
	mt := buildMCPTurn(roster, snap, "h", nil, results, allMCPTools(roster), nil)
	if len(mt.offered) != 0 || len(mt.off) != 1 || !strings.HasPrefix(mt.off[0].Reason, mcpOffSchema+":") {
		t.Fatalf("offered %v, off %v", mt.offered, mt.off)
	}
}

func TestMCPValidateArguments(t *testing.T) {
	schema := `{"type":"object","required":["n"],"additionalProperties":false,"properties":{
		"n":{"type":"integer","minimum":1,"maximum":10,"multipleOf":1},
		"s":{"type":"string","minLength":2,"maxLength":3,"enum":["ab","abc"]},
		"l":{"type":"array","items":{"type":"number"},"minItems":1,"uniqueItems":true},
		"o":{"anyOf":[{"type":"null"},{"type":"boolean"}]}}}`
	def := schemaDef(schema)
	for args, ok := range map[string]bool{
		`{"n":2}`:             true,
		`{"n":2.0}`:           true,
		`{"n":2.5}`:           false,
		`{"n":0}`:             false,
		`{"n":11}`:            false,
		`{}`:                  false,
		`{"n":1,"x":1}`:       false,
		`{"n":1,"s":"ab"}`:    true,
		`{"n":1,"s":"abcd"}`:  false,
		`{"n":1,"l":[1,2]}`:   true,
		`{"n":1,"l":[1,1.0]}`: false,
		`{"n":1,"l":[]}`:      false,
		`{"n":1,"o":null}`:    true,
		`{"n":1,"o":"x"}`:     false,
	} {
		err := validateMCPArguments(def, []byte(args))
		if (err == nil) != ok {
			t.Errorf("%s: err = %v, want ok=%v", args, err, ok)
		}
	}
}

// A count bound wider than int64 still constrains: it is compared without
// narrowing, never dropped.
func TestMCPValidateArgumentsHugeCountBounds(t *testing.T) {
	const huge = "9223372036854775808"
	def := schemaDef(`{"type":"object","properties":{
		"s":{"type":"string","minLength":` + huge + `},
		"l":{"type":"array","minItems":` + huge + `},
		"o":{"type":"object","minProperties":` + huge + `},
		"t":{"type":"string","maxLength":` + huge + `},
		"m":{"type":"array","maxItems":` + huge + `}}}`)
	if err := checkMCPSchema(def); err != nil {
		t.Fatal(err)
	}
	for args, ok := range map[string]bool{
		`{"s":""}`:      false,
		`{"l":[]}`:      false,
		`{"l":[1,2,3]}`: false,
		`{"o":{}}`:      false,
		`{"t":"abc"}`:   true,
		`{"m":[1,2,3]}`: true,
	} {
		err := validateMCPArguments(def, []byte(args))
		if (err == nil) != ok {
			t.Errorf("%s: err = %v, want ok=%v", args, err, ok)
		}
	}
}

// A reference names only a schema position, which checkMCPSchema has checked:
// a pointer into an annotation such as "default" or "const" names a value
// never checked as a schema, so the tool is unoffered rather than validated
// against it.
func TestMCPRefIntoAnAnnotationIsUnoffered(t *testing.T) {
	for _, s := range []string{
		`{"type":"object","default":{"enum":5},"$ref":"#/default"}`,
		`{"type":"object","const":{"allOf":7},"$ref":"#/const"}`,
		`{"type":"object","default":{"properties":{"q":{"pattern":"^a$"}}},"$ref":"#/default"}`,
		`{"type":"object","examples":[{"required":[1]}],"$ref":"#/examples/0"}`,
		`{"type":"object","$defs":{"x":{"default":{"enum":5}}},"$ref":"#/$defs/x/default"}`,
		`{"type":"object","properties":{"a":{"const":{"oneOf":1}}},"$ref":"#/properties/a/const"}`,
		`{"type":"object","$ref":"#/$defs"}`,
	} {
		if err := checkMCPSchema(schemaDef(s)); err == nil {
			t.Errorf("%s: supported", s)
		}
	}
	for _, s := range []string{
		`{"type":"object","properties":{"a":{"type":"string"},"b":{"$ref":"#/properties/a"}}}`,
		`{"type":"object","items":{"not":{"type":"null"}},"properties":{"b":{"$ref":"#/items/not"}}}`,
		`{"type":"object","additionalProperties":{"type":"integer"},"properties":{"b":{"$ref":"#/additionalProperties"}}}`,
	} {
		if err := checkMCPSchema(schemaDef(s)); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
}

// An element of "allOf", "anyOf" or "oneOf" is a schema position a reference
// may name; an index that is not canonical or out of range does not resolve.
func TestMCPRefIntoACombinatorElement(t *testing.T) {
	for _, s := range []string{
		`{"allOf":[{"type":"string"}],"$ref":"#/allOf/0"}`,
		`{"type":"object","anyOf":[true,{"type":"integer"}],"properties":{"b":{"$ref":"#/anyOf/1"}}}`,
		`{"type":"object","oneOf":[{"properties":{"q":{"type":"string"}}}],"properties":{"b":{"$ref":"#/oneOf/0/properties/q"}}}`,
	} {
		if err := checkMCPSchema(schemaDef(s)); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	for _, s := range []string{
		`{"type":"object","allOf":[{"type":"string"}],"$ref":"#/allOf/1"}`,
		`{"type":"object","allOf":[{"type":"string"}],"$ref":"#/allOf/00"}`,
		`{"type":"object","allOf":[{"type":"string"}],"$ref":"#/allOf/-1"}`,
		`{"type":"object","allOf":[{"type":"string"}],"$ref":"#/allOf"}`,
		`{"type":"object","anyOf":[{"default":{"enum":5}}],"$ref":"#/anyOf/0/default"}`,
	} {
		if err := checkMCPSchema(schemaDef(s)); err == nil {
			t.Errorf("%s: supported", s)
		}
	}
	def := schemaDef(`{"type":"object","$defs":{"u":{"anyOf":[{"type":"string"}]}},"properties":{"x":{"$ref":"#/$defs/u/anyOf/0"}}}`)
	if err := validateMCPArguments(def, []byte(`{"x":"s"}`)); err != nil {
		t.Errorf("string: %v", err)
	}
	if err := validateMCPArguments(def, []byte(`{"x":1}`)); err == nil {
		t.Error("integer: accepted")
	}
}

// A reference is a URI fragment: it is percent-decoded before it is read as a
// JSON pointer, so "a%20b" names the member "a b", and a malformed escape does
// not resolve.
func TestMCPRefIsPercentDecoded(t *testing.T) {
	for _, tc := range []struct{ decoded, literal, good, bad string }{
		{"string", "integer", `{"x":"s"}`, `{"x":1}`},
		{"integer", "string", `{"x":1}`, `{"x":"s"}`},
	} {
		def := schemaDef(`{"type":"object","$defs":{"a b":{"type":"` + tc.decoded + `"},"a%20b":{"type":"` + tc.literal + `"}},"properties":{"x":{"$ref":"#/$defs/a%20b"}}}`)
		if err := checkMCPSchema(def); err != nil {
			t.Fatalf("%v", err)
		}
		if err := validateMCPArguments(def, []byte(tc.good)); err != nil {
			t.Errorf("%s against %s: %v", tc.good, tc.decoded, err)
		}
		if err := validateMCPArguments(def, []byte(tc.bad)); err == nil {
			t.Errorf("%s against %s: accepted", tc.bad, tc.decoded)
		}
	}
	for _, s := range []string{
		`{"type":"object","$defs":{"a%20b":{"type":"integer"}},"$ref":"#/$defs/a%20b"}`,
		`{"type":"object","$defs":{"a%zzb":{"type":"integer"}},"$ref":"#/$defs/a%zzb"}`,
		`{"type":"object","$defs":{"a%2":{"type":"integer"}},"$ref":"#/$defs/a%2"}`,
	} {
		if err := checkMCPSchema(schemaDef(s)); err == nil {
			t.Errorf("%s: supported", s)
		}
	}
	// An encoded slash is a pointer separator once decoded; "~1" is a slash
	// within a member name.
	if err := checkMCPSchema(schemaDef(`{"type":"object","$defs":{"x":{"type":"string"}},"$ref":"#%2F$defs%2Fx"}`)); err != nil {
		t.Errorf("encoded separator: %v", err)
	}
	if err := checkMCPSchema(schemaDef(`{"type":"object","$defs":{"a/b":{"type":"string"}},"$ref":"#/$defs/a~1b"}`)); err != nil {
		t.Errorf("escaped slash: %v", err)
	}
}

// The validator refuses, without panicking, a keyword of the wrong shape.
func TestMCPValidatorDoesNotPanicOnAnUncheckedShape(t *testing.T) {
	for _, s := range []string{
		`{"type":"object","enum":5}`,
		`{"type":"object","allOf":7}`,
		`{"type":"object","anyOf":7}`,
		`{"type":"object","oneOf":7}`,
		`{"type":"object","required":[1]}`,
	} {
		if err := validateMCPArguments(schemaDef(s), []byte(`{"a":1}`)); err == nil {
			t.Errorf("%s: accepted", s)
		}
	}
}

func TestMCPValidationIsBounded(t *testing.T) {
	// A reference cycle exhausts the depth bound.
	cyc := schemaDef(`{"$ref":"#/$defs/a","$defs":{"a":{"$ref":"#/$defs/a"}}}`)
	if err := validateMCPArguments(cyc, []byte(`{}`)); !errors.Is(err, errMCPValidationBound) {
		t.Fatalf("cycle: %v", err)
	}
	// Many items under a nested anyOf exhaust the step bound.
	items := strings.TrimSuffix(strings.Repeat("0,", 4000), ",")
	wide := schemaDef(`{"type":"object","properties":{"v":{"type":"array","items":{"anyOf":[{"type":"string"},{"type":"integer"},{"type":"null"}]}}}}`)
	if err := validateMCPArguments(wide, []byte(fmt.Sprintf(`{"v":[%s]}`, items))); !errors.Is(err, errMCPValidationBound) {
		t.Fatalf("wide: %v", err)
	}
}

func TestMCPCanonicalArguments(t *testing.T) {
	for _, bad := range []string{`{"a":1,"a":2}`, `[1]`, `"x"`, `{`} {
		if _, err := mcpCanonicalArguments(json.RawMessage(bad)); err == nil {
			t.Errorf("%s: accepted", bad)
		}
	}
	got, err := mcpCanonicalArguments(json.RawMessage(` {"b":1, "a":2} `))
	if err != nil || string(got) != `{"a":2,"b":1}` {
		t.Fatalf("got %q, %v", got, err)
	}
}

// Under the legacy revision two participants never share a remote session,
// and share a local one only under instance = "run".
func TestMCPSessionOwner(t *testing.T) {
	remote := config.MCPServer{Transport: config.MCPTransportHTTP}
	local := config.MCPServer{Transport: config.MCPTransportStdio, Instance: config.MCPInstanceTurn}
	run := config.MCPServer{Transport: config.MCPTransportStdio, Instance: config.MCPInstanceRun}
	for name, cfg := range map[string]config.MCPServer{"remote": remote, "local": local} {
		if mcpSessionOwner(cfg, "t1", "author") == mcpSessionOwner(cfg, "t1", "reviewer") {
			t.Errorf("%s: participants share an owner", name)
		}
		if mcpSessionOwner(cfg, "t1", "author") == mcpSessionOwner(cfg, "t2", "author") {
			t.Errorf("%s: turns share an owner", name)
		}
	}
	if mcpSessionOwner(run, "t1", "author") != mcpSessionOwner(run, "t2", "reviewer") {
		t.Error("run instance is not shared")
	}
	if mcpSessionOwner(config.MCPServer{Transport: config.MCPTransportHTTP, Instance: config.MCPInstanceRun}, "t1", "a") == mcpSessionOwner(remote, "t1", "b") {
		t.Error("a remote server shares a session")
	}
}
