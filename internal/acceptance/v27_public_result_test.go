package acceptance

import (
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/tools"
)

// v27 delta, section 9, lines 7, 11a and 11b at the screener, where no network
// is involved: what a result adds to the public set, and what it does not.

const pubName = "public-result-name-20+"

// Line 7: whatever route a byte sequence came by, the corpus holds it and the
// public set does not, so a URL carrying it is refused.
func TestPublicResult_OtherRoutesPutNothingPublic(t *testing.T) {
	for _, route := range []tools.Route{tools.RouteSnapshotRead, tools.RouteStagedWrite, tools.RouteBase, tools.RouteDiff,
		tools.RouteHistory, tools.RouteCommandOutput, tools.RouteMCPResult} {
		s := tools.NewURLScreener(0)
		s.AddBytes(route, []byte("it returned "+pubName))
		presendWantRule(t, s.Screen("https://pub.test/"+pubName), tools.RuleCanary)
	}
}

// Lines 11a and 11b: a result is public less the windows its own request held,
// in every view the check takes of the request, whether or not the corpus held
// anything when the result was added. A window the request did not hold is
// public, and the request itself stays public for its recipient.
func TestPublicResult_ExclusionOfTheCallsOwnRequest(t *testing.T) {
	const other, second = "second-name-in-the-page", "request-only-name-here"
	enc := strings.ReplaceAll(second, "-", "%2D")
	for _, tc := range []struct{ name, reqURL, result string }{
		{"as sent", "https://pub.test/" + pubName, pubName + " " + other},
		{"decoded", "https://pub.test/" + enc, second + " " + other},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := tools.NewURLScreener(0) // the corpus is empty
			s.AddPublicSentURL(tc.reqURL)
			s.AddPublicResult([]byte(tc.result), tc.reqURL)
			s.AddBytes(tools.RouteSnapshotRead, []byte(pubName+" "+second+" "+other))
			presendWantRule(t, s.Screen("https://other.test/"+strings.Split(tc.result, " ")[0]), tools.RuleCanary)
			presendWantAllowed(t, s.Screen("https://other.test/"+other))
			if strings.Contains(tc.reqURL, pubName) {
				presendWantAllowed(t, s.Screen(tc.reqURL))
			}
		})
	}
}

// A query is a call's request too: a search response repeating it adds none of
// its windows.
func TestPublicResult_SearchResponseRepeatingItsQuery(t *testing.T) {
	s := tools.NewURLScreener(0)
	q := tools.QueryURL("search.test", pubName)
	s.AddPublicResult([]byte("you searched "+pubName+" and more-fresh-bytes-here"), q)
	s.AddBytes(tools.RouteSnapshotRead, []byte(pubName+" and more-fresh-bytes-here"))
	presendWantRule(t, s.Screen("https://pub.test/"+pubName), tools.RuleCanary)
	presendWantAllowed(t, s.Screen("https://pub.test/more-fresh-bytes-here"))
}
