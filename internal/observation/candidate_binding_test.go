package observation

import (
	"testing"

	"github.com/boldfield/syndic/internal/candidate"
)

// A staged file's content, a base the change set was made against and a
// snapshotted base each change the candidate hash: the first two through the
// change set, the last through the snapshot the change set is bound to.
func TestStagedFileAndSnapshottedBaseChangeCandidateHash(t *testing.T) {
	const hexC = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	hash := func(t *testing.T, records []Record, changes []Change) string {
		t.Helper()
		snap, err := SnapshotHash(records)
		if err != nil {
			t.Fatal(err)
		}
		ch, err := ChangesHash(changes, snap)
		if err != nil {
			t.Fatal(err)
		}
		h, err := candidate.HashV2(candidate.Identity{
			ManifestHash: "m1", TurnID: "t1", AuthorAttemptID: "att1",
			Content: []byte("answer"), ChangesHash: ch,
		})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	base := hash(t, goldenRecords(), goldenChanges())
	if again := hash(t, goldenRecords(), goldenChanges()); again != base {
		t.Fatalf("the same inputs hash to %s and %s", base, again)
	}

	stagedContent := goldenChanges()
	stagedContent[0].NewSHA = hexC
	stagedLength := goldenChanges()
	stagedLength[0].NewLen++
	changedBase := goldenChanges()
	changedBase[0].BaseSHA = hexC
	snapshottedBase := goldenRecords()
	snapshottedBase[0].Value = hexC

	for name, h := range map[string]string{
		"staged file content":      hash(t, goldenRecords(), stagedContent),
		"staged file length":       hash(t, goldenRecords(), stagedLength),
		"change set base":          hash(t, goldenRecords(), changedBase),
		"snapshotted base content": hash(t, snapshottedBase, goldenChanges()),
	} {
		if h == base {
			t.Errorf("changing the %s leaves the candidate hash unchanged", name)
		}
	}
}
