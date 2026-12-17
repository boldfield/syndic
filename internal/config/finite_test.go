package config

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestValidateRefusesInfiniteNumbers(t *testing.T) {
	inf := math.Inf(1)
	negInf := math.Inf(-1)
	tests := []struct {
		name   string
		mutate func(*Roster)
		want   string
	}{
		{"participant +inf", func(r *Roster) { r.Participants[0].BytesPerToken = &inf }, `participant "author" bytes_per_token must be finite`},
		{"participant -inf", func(r *Roster) { r.Participants[0].BytesPerToken = &negInf }, `participant "author" bytes_per_token must be finite`},
		{"endpoint +inf", func(r *Roster) { r.Endpoints[0].TokensPerByteMax = &inf }, `endpoint "ep1" tokens_per_byte_max must be finite`},
		{"selector +inf", func(r *Roster) {
			r.Selector = &Selector{Model: "gpt4", Endpoint: "ep1", BytesPerToken: &inf}
		}, "selector: bytes_per_token must be finite"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := makeBaseRoster()
			tc.mutate(r)
			err := r.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate = %v, want %q", err, tc.want)
			}
		})
	}
}

// TestRosterFloatFieldsAreAllValidated walks the roster types and fails when a
// float64 field exists that this list does not account for, so a new numeric
// key cannot reach the manifest without a finiteness check being written.
func TestRosterFloatFieldsAreAllValidated(t *testing.T) {
	found := map[string]bool{}
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type, string)
	walk = func(typ reflect.Type, path string) {
		switch typ.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array:
			walk(typ.Elem(), path)
		case reflect.Map:
			walk(typ.Elem(), path+"[]")
		case reflect.Float32, reflect.Float64:
			found[path] = true
		case reflect.Struct:
			if seen[typ] {
				return
			}
			seen[typ] = true
			for i := 0; i < typ.NumField(); i++ {
				f := typ.Field(i)
				if !f.IsExported() {
					continue
				}
				walk(f.Type, path+"."+f.Name)
			}
			delete(seen, typ)
		}
	}
	walk(reflect.TypeOf(Roster{}), "Roster")
	var got []string
	for p := range found {
		got = append(got, p)
	}
	sort.Strings(got)
	// Each is refused when NaN, infinite or out of range by Validate.
	want := []string{
		"Roster.Budgets.CalibrationSafety",
		"Roster.Budgets.ContextMargin",
		"Roster.Endpoints.TokensPerByteMax",
		"Roster.Participants.BytesPerToken",
		"Roster.Presets[].Budgets.CalibrationSafety",
		"Roster.Presets[].Budgets.ContextMargin",
		"Roster.Quick[].Budgets.CalibrationSafety",
		"Roster.Quick[].Budgets.ContextMargin",
		"Roster.Selector.BytesPerToken",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("float fields = %v, want %v (add a +Inf case to TestEveryRosterFloatIsRefusedWhenInfinite)", got, want)
	}
}

// TestEveryRosterFloatIsRefusedWhenInfinite sets each float field found by the
// walk to +Inf on a valid roster and requires Validate to refuse it; a float
// field with no setter here fails the walk test above.
func TestEveryRosterFloatIsRefusedWhenInfinite(t *testing.T) {
	inf := math.Inf(1)
	setters := map[string]func(*Roster){
		"Roster.Budgets.CalibrationSafety":           func(r *Roster) { r.Budgets.CalibrationSafety = &inf },
		"Roster.Budgets.ContextMargin":               func(r *Roster) { r.Budgets.ContextMargin = &inf },
		"Roster.Endpoints.TokensPerByteMax":          func(r *Roster) { r.Endpoints[0].TokensPerByteMax = &inf },
		"Roster.Participants.BytesPerToken":          func(r *Roster) { r.Participants[0].BytesPerToken = &inf },
		"Roster.Presets[].Budgets.CalibrationSafety": func(r *Roster) { withPreset(r, func(p *Preset) { p.Budgets = &Budgets{CalibrationSafety: &inf} }) },
		"Roster.Presets[].Budgets.ContextMargin":     func(r *Roster) { withPreset(r, func(p *Preset) { p.Budgets = &Budgets{ContextMargin: &inf} }) },
		"Roster.Quick[].Budgets.CalibrationSafety": func(r *Roster) {
			r.Quick = map[string]QuickProfile{"q": {Preset: "review", Budgets: &Budgets{CalibrationSafety: &inf}}}
		},
		"Roster.Quick[].Budgets.ContextMargin": func(r *Roster) {
			r.Quick = map[string]QuickProfile{"q": {Preset: "review", Budgets: &Budgets{ContextMargin: &inf}}}
		},
		"Roster.Selector.BytesPerToken": func(r *Roster) {
			r.Selector = &Selector{Model: "gpt4", Endpoint: "ep1", BytesPerToken: &inf}
		},
	}
	for path, set := range setters {
		t.Run(path, func(t *testing.T) {
			r := makeBaseRoster()
			if err := r.Validate(); err != nil {
				t.Fatalf("base roster invalid: %v", err)
			}
			set(r)
			if err := r.Validate(); err == nil {
				t.Fatalf("Validate accepted +Inf at %s", path)
			}
		})
	}
}

func withPreset(r *Roster, f func(*Preset)) {
	for name, p := range r.Presets {
		f(&p)
		r.Presets[name] = p
		return
	}
}

func TestValidateRefusalsSortedAndStable(t *testing.T) {
	build := func() *Roster {
		r := makeBaseRoster()
		for _, n := range []string{"zeta", "alpha", "mid", "beta"} {
			r.Presets[n] = Preset{Mode: "review", Author: "ghost-" + n, RequiredReviewers: []string{"reviewer"}}
		}
		return r
	}
	first := build().Validate()
	if first == nil {
		t.Fatal("expected refusals")
	}
	lines := strings.Split(first.Error(), "\n")
	if !sort.StringsAreSorted(lines) {
		t.Fatalf("refusals not sorted: %q", lines)
	}
	for i := 0; i < 20; i++ {
		if got := build().Validate().Error(); got != first.Error() {
			t.Fatalf("run %d differs:\n%s\nvs\n%s", i, got, first.Error())
		}
	}
}

func TestLoadWithBytesReturnsParsedBuffer(t *testing.T) {
	want, err := os.ReadFile("testdata/example.toml")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "roster.toml")
	if err := os.WriteFile(path, want, 0o600); err != nil {
		t.Fatal(err)
	}
	roster, got, err := LoadWithBytes(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("returned bytes differ from the file")
	}
	reparsed, err := Parse(got)
	if err != nil || !reflect.DeepEqual(roster, reparsed) {
		t.Fatalf("roster is not the parse of the returned bytes: %v", err)
	}
}
