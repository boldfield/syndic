package engine_test

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/boldfield/syndic/internal/config"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/sandbox"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

// refusalCase is one refusal the acceptance phase can return.
type refusalCase struct {
	name string
	// roster is the text the start and the check are given; empty keeps the
	// valid roster.
	roster string
	// refuseAdapters makes the adapter constructor fail for a participant.
	refuseAdapters bool
	// marked seeds the journal with the file-holding mark of the docs server
	// before the phase and the start run (step 2).
	marked bool
	want   string
}

func replaceOnce(t *testing.T, s, from, to string) string {
	t.Helper()
	out := strings.Replace(s, from, to, 1)
	if out == s {
		t.Fatalf("edit %q did not apply", from)
	}
	return out
}

// TestAcceptanceRefusalsAreReturnedByTheCheckAndAStart enumerates every
// refusal the acceptance phase can return and asserts the phase (what the
// check runs) and a start return the same sorted lines for each.
func TestAcceptanceRefusalsAreReturnedByTheCheckAndAStart(t *testing.T) {
	valid := execRoster("")
	networked := execRoster(`network_allow = ["example.com"]` + "\n")
	noReferee := enginetest.RosterTOML
	webPreset := "\n[presets.web]\nmode = \"solo\"\nauthor = \"author\"\nrequired_reviewers = []\ntools = [\"read\", \"web\"]\n"
	execPreset := "\n[presets.exec]\nmode = \"solo\"\nauthor = \"author\"\nrequired_reviewers = []\ntools = [\"read\", \"exec\"]\n"
	mcpServer := "\n[mcp.docs]\ntransport = \"stdio\"\ncommand = \"docs-server\"\nargs = [\"--serve\"]\n[mcp.docs.tools]\nalpha = \"read\"\n"
	mcpPreset := "\n[presets.mcpsolo]\nmode = \"solo\"\nauthor = \"author\"\nrequired_reviewers = []\ntools = [\"mcp:docs\"]\n"
	markedRoster := egressRoster(t) + mcpServer + "\n[presets.mcpreview2]\nmode = \"review\"\nauthor = \"author\"\nrequired_reviewers = [\"reviewer\"]\nreviewer_tools = [\"mcp:docs\"]\n"
	cases := []refusalCase{
		{name: "role eligibility", roster: replaceOnce(t, valid, `required_reviewers = ["reviewer"]`, `required_reviewers = ["author"]`), want: "is not eligible for reviewer role"},
		{name: "web grant without referee_model", roster: noReferee + webPreset, want: "has no referee_model but web tools are required"},
		{name: "exec grant without referee_model", roster: noReferee + execPreset, want: "has no referee_model but exec tools are required"},
		{name: "mcp grant without referee_model", roster: noReferee + mcpServer + mcpPreset, want: "has no referee_model but MCP tools are granted"},
		{name: "journal mark drops file_egress", roster: markedRoster, marked: true, want: "requires file egress"},
		{name: "toml syntax", roster: valid + "\n[[[bad", want: "failed to parse TOML"},
		{name: "unknown key", roster: "no_such_key = 1\n" + valid, want: "no_such_key"},
		{name: "preset unknown participant", roster: replaceOnce(t, valid, `author = "author"`, `author = "nobody"`), want: "nobody"},
		{name: "participant bytes_per_token inf", roster: replaceOnce(t, valid, "pool = \"default\"\n\n[[participants]]\nid = \"reviewer\"", "pool = \"default\"\nbytes_per_token = inf\n\n[[participants]]\nid = \"reviewer\""), want: "bytes_per_token must be finite"},
		{name: "endpoint tokens_per_byte_max inf", roster: replaceOnce(t, valid, "tokens_per_byte_max = 1.0", "tokens_per_byte_max = inf"), want: "tokens_per_byte_max must be finite"},
		{name: "network_allow without N2", roster: networked, want: "does not enforce N2"},
		{name: "route not served", refuseAdapters: true, want: "adapter for participant"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var refuse atomic.Bool
			be := passingBackend(sandbox.Caps(sandbox.F, sandbox.N1, sandbox.P, sandbox.D))
			opts := append(execOpts(t, be, fakeShell(t, "bash")),
				enginetest.WithAdapters(func(p config.Participant, _ config.EndpointProfile) (transport.Adapter, string, error) {
					if refuse.Load() {
						return nil, "", errors.New("route not served by this build")
					}
					return fake.New(nil, fake.Options{}), enginetest.AdapterVersion, nil
				}),
				enginetest.NoStart())
			h := enginetest.New(t, valid, nil, opts...)
			text := tc.roster
			if text == "" {
				text = valid
			}
			if err := os.WriteFile(h.RosterPath, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			refuse.Store(tc.refuseAdapters)
			if tc.marked {
				if err := h.Store.Tx(markDestination); err != nil {
					t.Fatal(err)
				}
			}

			// The check: the phase alone, on the bytes.
			_, checkErr := engine.AcceptRoster(h.Engine.AcceptInput([]byte(text)))
			checkLines := engine.RefusalLines(checkErr)
			if len(checkLines) == 0 || !strings.Contains(strings.Join(checkLines, "\n"), tc.want) {
				t.Fatalf("phase err = %v, want refusal lines containing %q", checkErr, tc.want)
			}
			if !sortedBytewise(checkLines) {
				t.Fatalf("lines not sorted: %q", checkLines)
			}

			startErr := h.Engine.Start()
			if got := engine.RefusalLines(startErr); !reflect.DeepEqual(got, checkLines) {
				t.Fatalf("start lines %q, check lines %q", got, checkLines)
			}
		})
	}
}

func sortedBytewise(lines []string) bool {
	for i := 1; i < len(lines); i++ {
		if lines[i-1] > lines[i] {
			return false
		}
	}
	return true
}

// TestAcceptanceRefereeAdapterThatCannotBeBuiltIsNotARefusal: the phase
// passes and a start succeeds, degraded (the endpoint's web tools unoffered).
func TestAcceptanceRefereeAdapterThatCannotBeBuiltIsNotARefusal(t *testing.T) {
	var refuse atomic.Bool
	h := enginetest.New(t, refereeRoster(""), nil,
		enginetest.WithAdapters(func(p config.Participant, _ config.EndpointProfile) (transport.Adapter, string, error) {
			if refuse.Load() && p.ID != "author" && p.ID != "reviewer" {
				return nil, "", errors.New("cannot build")
			}
			return fake.New(nil, fake.Options{}), enginetest.AdapterVersion, nil
		}),
		enginetest.NoStart())
	refuse.Store(true)
	text, err := os.ReadFile(h.RosterPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.AcceptRoster(h.Engine.AcceptInput(text)); err != nil {
		t.Fatalf("phase refused: %v", err)
	}
	if err := h.Engine.Start(); err != nil {
		t.Fatalf("start refused: %v", err)
	}
	if h.Engine.Hello().State != "started" {
		t.Fatalf("state %q", h.Engine.Hello().State)
	}
}

// TestStartReturnsNoRefusalOfTheRosterAfterThePhase: a start that fails after
// the acceptance phase returns an error that is not a refusal of the roster.
func TestStartReturnsNoRefusalOfTheRosterAfterThePhase(t *testing.T) {
	boom := errors.New("injected")
	for _, tc := range []struct {
		name         string
		load, recove func() error
	}{
		{"hold loading", func() error { return boom }, nil},
		{"apply recovery", nil, func() error { return boom }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := enginetest.New(t, enginetest.RosterTOML, nil, enginetest.WithStartFailures(tc.load, tc.recove), enginetest.NoStart())
			err := h.Engine.Start()
			if err == nil || !errors.Is(err, boom) {
				t.Fatalf("Start err = %v, want the injected failure", err)
			}
			var re *engine.RosterError
			if errors.As(err, &re) || engine.RefusalLines(err) != nil {
				t.Fatalf("a failure after the phase is a refusal of the roster: %v", err)
			}
		})
	}
}

// TestHelloNeverReportsStartedForAFailedStart (R9): with a start made to fail
// in hold loading, and in apply recovery, after engine_started is journaled, a
// client polling hello throughout never sees started.
func TestHelloNeverReportsStartedForAFailedStart(t *testing.T) {
	boom := errors.New("injected")
	for _, tc := range []struct {
		name         string
		load, recove func() error
	}{
		{"hold loading", func() error { return boom }, nil},
		{"apply recovery", nil, func() error { return boom }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := enginetest.New(t, enginetest.RosterTOML, nil, enginetest.WithStartFailures(tc.load, tc.recove), enginetest.NoStart())
			var (
				wg      sync.WaitGroup
				stop    atomic.Bool
				started atomic.Bool
			)
			wg.Add(1)
			go func() {
				defer wg.Done()
				for !stop.Load() {
					hello := h.Engine.Hello()
					if hello.State == "started" || hello.ManifestHash != nil && hello.State != "started" {
						started.Store(true)
					}
				}
			}()
			err := h.Engine.Start()
			stop.Store(true)
			wg.Wait()
			if !errors.Is(err, boom) {
				t.Fatalf("Start err = %v", err)
			}
			if started.Load() {
				t.Fatal("hello reported started (or a manifest hash) during a failed start")
			}
			if st := h.Engine.Hello().State; st == "started" {
				t.Fatalf("hello after the failed start reports %q", st)
			}
			// engine_started was journaled before the failure.
			if countEvents(h, "engine_started") != 1 {
				t.Fatal("test premise: engine_started was not journaled")
			}
		})
	}
}
