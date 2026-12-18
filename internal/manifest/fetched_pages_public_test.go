package manifest

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/boldfield/syndic/internal/config"
)

func webRoster(fp *bool) *config.Roster {
	r := effortRoster(config.DialectChatCompletionsV1, "", nil)
	r.Tools = &config.ToolsConfig{Web: &config.WebConfig{AllowedHosts: []string{"example.test"}, FetchedPagesPublic: fp}}
	return r
}

// With the key absent or true no manifest byte changes; with false the
// manifest records it.
func TestFetchedPagesPublicInManifest(t *testing.T) {
	enc := func(fp *bool) []byte {
		m, err := rosterToMap(webRoster(fp))
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	yes, no := true, false
	absent := enc(nil)
	if !reflect.DeepEqual(absent, enc(&yes)) {
		t.Errorf("true changed the manifest:\n%s\n%s", absent, enc(&yes))
	}
	if reflect.DeepEqual(absent, enc(&no)) {
		t.Error("false left the manifest unchanged")
	}
	var got map[string]interface{}
	if err := json.Unmarshal(enc(&no), &got); err != nil {
		t.Fatal(err)
	}
	web := got["tools"].(map[string]interface{})["web"].(map[string]interface{})
	if web["fetched_pages_public"] != false {
		t.Errorf("web = %v, want fetched_pages_public false", web)
	}
	if _, ok := web["allowed_hosts"]; !ok {
		t.Error("allowed_hosts lost")
	}
}
