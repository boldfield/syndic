package config

import (
	"strings"
	"testing"
)

const fetchedPagesRoster = `
[[endpoints]]
name = "local"
base_url = "http://localhost:1"
dialect = "chat_completions_v1"
models = ["m"]

[[participants]]
id = "a"
endpoint = "local"
model = "m"
`

func TestFetchedPagesPublicResolution(t *testing.T) {
	cases := []struct {
		name, extra string
		want        bool
	}{
		{"absent", "", true},
		{"table without key", "[tools.web]\nallowed_hosts = [\"example.test\"]\n", true},
		{"true", "[tools.web]\nfetched_pages_public = true\n", true},
		{"false", "[tools.web]\nfetched_pages_public = false\n", false},
	}
	for _, c := range cases {
		r, err := Parse([]byte(fetchedPagesRoster + c.extra))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := r.FetchedPagesPublic(); got != c.want {
			t.Errorf("%s: FetchedPagesPublic() = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestFetchedPagesPublicNotBooleanRefused(t *testing.T) {
	for _, v := range []string{`"false"`, `0`, `"yes"`} {
		_, err := Parse([]byte(fetchedPagesRoster + "[tools.web]\nfetched_pages_public = " + v + "\n"))
		if err == nil {
			t.Errorf("value %s accepted at roster load", v)
		} else if !strings.Contains(err.Error(), "fetched_pages_public") && !strings.Contains(err.Error(), "bool") {
			t.Errorf("value %s: error %q does not name the problem", v, err)
		}
	}
}
