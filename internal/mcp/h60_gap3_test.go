package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/secretstore"
)

// Replacing a static credential's value changes server_identity, and neither
// the value nor its stored digest is in the identity that is journaled.
func TestEnvSecretReplacementChangesIdentityWithoutLeaking(t *testing.T) {
	dir := t.TempDir()
	store, err := secretstore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	const v1, v2 = "static-secret-value-one", "static-secret-value-two"
	p := PresentInputs{
		Table: localServer(), Local: true, PolicyHash: "p1",
		Env: map[string]SecretValue{"TOKEN": {Ref: "env:SRV_TOKEN", Value: []byte(v1)}},
	}
	id1, err := PresentServerIdentity(store, p)
	if err != nil {
		t.Fatal(err)
	}
	p.Env = map[string]SecretValue{"TOKEN": {Ref: "env:SRV_TOKEN", Value: []byte(v2)}}
	id2, err := PresentServerIdentity(store, p)
	if err != nil {
		t.Fatal(err)
	}
	if id1 == id2 {
		t.Fatal("replacing the value kept server_identity")
	}
	needles := []string{v1, v2}
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var d struct {
			Statics map[string]struct {
				Digest string `json:"digest"`
			} `json:"statics"`
		}
		if json.Unmarshal(raw, &d) == nil {
			for _, s := range d.Statics {
				if s.Digest != "" {
					needles = append(needles, s.Digest)
				}
			}
		}
	}
	for _, id := range []string{id1, id2} {
		for _, n := range needles {
			if strings.Contains(id, n) {
				t.Fatalf("identity %q carries %q", id, n)
			}
		}
	}
}

// Replacing the value of a remote server's static `auth` credential changes
// its generation and server_identity, and neither the value nor its stored
// digest is in the identity.
func TestStaticAuthReplacementChangesIdentityWithoutLeaking(t *testing.T) {
	dir := t.TempDir()
	store, err := secretstore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	const v1, v2 = "static-auth-value-one", "static-auth-value-two"
	p := PresentInputs{
		Table: remoteServer(), PolicyHash: "p1",
		Auth: &SecretValue{Ref: "env:SRV_AUTH", Value: []byte(v1)},
	}
	id1, err := PresentServerIdentity(store, p)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := PresentServerIdentity(store, p); again != id1 {
		t.Fatal("an unchanged auth secret changed server_identity")
	}
	p.Auth = &SecretValue{Ref: "env:SRV_AUTH", Value: []byte(v2)}
	id2, err := PresentServerIdentity(store, p)
	if err != nil {
		t.Fatal(err)
	}
	if id1 == id2 {
		t.Fatal("replacing the auth value kept server_identity")
	}
	needles := []string{v1, v2}
	g1, err := store.Static("env:SRV_AUTH", []byte(v1))
	if err != nil {
		t.Fatal(err)
	}
	g2, err := store.Static("env:SRV_AUTH", []byte(v2))
	if err != nil {
		t.Fatal(err)
	}
	if g1 == g2 {
		t.Fatal("replacing the auth value kept its generation")
	}
	for _, id := range []string{id1, id2} {
		for _, n := range needles {
			if strings.Contains(id, n) {
				t.Fatalf("identity %q carries %q", id, n)
			}
		}
	}
}
