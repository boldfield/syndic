package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"testing"
)

// pinnedDeferredHash is the hash of mcp_describe and mcp_call. Change it only
// when the definitions are changed on purpose.
const pinnedDeferredHash = "a9489195ede23dc78b1cf043ba4473d9dcad1ca0146bf3bd2c9633a54a3db021"

func TestDeferredDefinitionsFixed(t *testing.T) {
	defs := DeferredDefinitions()
	if len(defs) != 2 || defs[0].Function.Name != "mcp_describe" || defs[1].Function.Name != "mcp_call" {
		t.Fatalf("definitions = %+v", defs)
	}
	for _, d := range defs {
		if d.Type != "function" || d.Function.Description == "" {
			t.Errorf("%s: type %q, description %q", d.Function.Name, d.Type, d.Function.Description)
		}
		props := d.Function.Parameters["properties"].(map[string]interface{})
		if props["server"].(map[string]interface{})["type"] != "string" || props["tool"].(map[string]interface{})["type"] != "string" {
			t.Errorf("%s: server and tool must be strings", d.Function.Name)
		}
	}
	call := defs[1].Function.Parameters
	if call["properties"].(map[string]interface{})["arguments"].(map[string]interface{})["type"] != "object" {
		t.Error("mcp_call arguments is not an object")
	}
	if !reflect.DeepEqual(call["required"], []string{"server", "tool"}) {
		t.Errorf("mcp_call required = %v", call["required"])
	}
	if !reflect.DeepEqual(defs[0].Function.Parameters["required"], []string{"server", "tool"}) {
		t.Errorf("mcp_describe required = %v", defs[0].Function.Parameters["required"])
	}
}

func TestDeferredDefinitionsAreApartFromTheCanonicalList(t *testing.T) {
	for _, d := range All() {
		if d.Function.Name == NameMCPDescribe || d.Function.Name == NameMCPCall {
			t.Errorf("%s is in the canonical list", d.Function.Name)
		}
	}
	if len(All()) != 10 || DefinitionsHash() != pinnedHash {
		t.Error("the canonical list or its hash moved")
	}
}

func TestDeferredDefinitionsHashPinned(t *testing.T) {
	sum := sha256.Sum256(DeferredCanonicalJSON())
	if got := hex.EncodeToString(sum[:]); got != DeferredDefinitionsHash() {
		t.Errorf("hash %q is not the hash of the canonical bytes %q", DeferredDefinitionsHash(), got)
	}
	if DeferredDefinitionsHash() != pinnedDeferredHash {
		t.Errorf("DeferredDefinitionsHash = %q, want pinned %q", DeferredDefinitionsHash(), pinnedDeferredHash)
	}
}

func TestDeferredDefinitionsAreCopies(t *testing.T) {
	a := DeferredDefinitions()
	a[0].Function.Parameters["properties"].(map[string]interface{})["extra"] = 1
	a[1].Function.Name = "changed"
	if DeferredDefinitionsHash() != pinnedDeferredHash || DeferredDefinitions()[1].Function.Name != NameMCPCall {
		t.Error("the fixed definitions were changed through a returned copy")
	}
	b := DeferredCanonicalJSON()
	b[0] = 'x'
	if DeferredCanonicalJSON()[0] == 'x' {
		t.Error("canonical bytes were changed through a returned copy")
	}
}
