package engine_test

import (
	"os"
	"testing"

	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
)

// TestMain turns terminal delivery off for every test by default: a delivery
// races the assertions of tests that count calls, attempts or events after a
// turn ends. Tests of delivery turn it back on with EnableDelivery. It also
// opens the harness journals unsynced: this package's tests commit often and
// throw their journals away, and the per-commit fsync dominated their run
// time on a busy disk.
func TestMain(m *testing.M) {
	engine.DisableDelivery()
	enginetest.UnsyncedJournals()
	os.Exit(m.Run())
}
