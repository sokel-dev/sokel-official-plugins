package main

import (
	"strconv"
	"testing"

	"github.com/sokel-dev/sokel-official-plugins/feed/schema"
)

func TestCursorFirstPollUsesLatestDatedBatch(t *testing.T) {
	items := []schema.Item{
		{ID: "middle", PublishedAt: "2026-08-19T02:00:00Z"},
		{ID: "newest", PublishedAt: "2026-08-19T03:00:00Z"},
		{ID: "oldest", PublishedAt: "2026-08-19T01:00:00Z"},
	}
	kept, next, more := filterNew(items, cursor{}, 2, true)
	if more || len(kept) != 2 || kept[0].ID != "middle" || kept[1].ID != "newest" {
		t.Fatalf("first poll should return the latest two in chronological order: %v, has more %t", kept, more)
	}
	if next.T != "2026-08-19T03:00:00Z" {
		t.Fatalf("expected checkpoint at the newest entry, got %q", next.T)
	}
}

func TestCursorStableUndatedFeedDoesNotRepeat(t *testing.T) {
	items := undatedItems(seenWindow + 10)
	kept, next, more := filterNew(items, cursor{}, seenWindow, true)
	if more || len(kept) != seenWindow || kept[0].ID != items[0].ID || kept[len(kept)-1].ID != items[seenWindow-1].ID {
		t.Fatalf("first undated poll should use source order without backfill: returned %d, has more %t", len(kept), more)
	}
	wire := next.dump()
	for poll := range 3 {
		kept, next, more = filterNew(items, parseCursor(wire), seenWindow, false)
		if len(kept) != 0 || more || next.dump() != wire {
			t.Fatalf("stable poll %d returned %d entries or changed the cursor", poll+2, len(kept))
		}
	}
}

func TestCursorDrainsStableUndatedFeedFromLegacyCursor(t *testing.T) {
	items := undatedItems(seenWindow + 30)
	wire := "|" + shortHash(items[0].ID)
	for i := 1; i < len(items); {
		kept, next, more := filterNew(items, parseCursor(wire), 10, false)
		wantCount := min(10, len(items)-i)
		if len(kept) != wantCount || more != (i+wantCount < len(items)) {
			t.Fatalf("page starting at %d returned %d, has more %t", i, len(kept), more)
		}
		for j, item := range kept {
			if want := items[i+j].ID; item.ID != want {
				t.Fatalf("repeated or skipped undated entry at %d: got %q, want %q", i+j, item.ID, want)
			}
		}
		i += len(kept)
		wire = next.dump()
	}
	kept, next, more := filterNew(items, parseCursor(wire), 10, false)
	if len(kept) != 0 || more || next.dump() != wire {
		t.Fatalf("drained undated feed was repeated: returned %d, has more %t", len(kept), more)
	}
}

func TestCursorDatedDeltaUsesOldestUnseenFirst(t *testing.T) {
	items := []schema.Item{
		{ID: "three", PublishedAt: "2026-08-19T03:00:00Z"},
		{ID: "one", PublishedAt: "2026-08-19T01:00:00Z"},
		{ID: "two", PublishedAt: "2026-08-19T02:00:00Z"},
	}
	old := parseCursor(`{"t":"2026-08-19T01:00:00Z","seen":["` + shortHash("one") + `"]}`)
	kept, next, more := filterNew(items, old, 1, false)
	if len(kept) != 1 || kept[0].ID != "two" || !more || next.T != "2026-08-19T02:00:00Z" {
		t.Fatalf("dated delta must continue from the oldest unseen entry: %v, %v, %t", kept, next, more)
	}
	kept, _, more = filterNew(items, parseCursor(next.dump()), 1, false)
	if len(kept) != 1 || kept[0].ID != "three" || more {
		t.Fatalf("next dated page must contain only the newest unseen entry: %v, %t", kept, more)
	}
}

func TestCursorStableUndatedCheckpointStillProcessesNewDatedEntries(t *testing.T) {
	items := append(undatedItems(seenWindow+10),
		schema.Item{ID: "dated", PublishedAt: "2026-08-19T01:00:00Z"})
	kept, next, more := filterNew(items, cursor{}, 1, true)
	if len(kept) != 1 || kept[0].ID != "dated" || more {
		t.Fatalf("the first batch should contain the newest dated item: %v, %t", kept, more)
	}
	items = append(items, schema.Item{ID: "newer", PublishedAt: "2026-08-19T02:00:00Z"})
	kept, _, more = filterNew(items, parseCursor(next.dump()), 1, false)
	if len(kept) != 1 || kept[0].ID != "newer" || more {
		t.Fatalf("the updated batch should contain only the new dated item: %v, %t", kept, more)
	}
}

func TestCursorChangedUndatedSnapshotStillProcessesNewEntries(t *testing.T) {
	items := undatedItems(seenWindow)
	_, next, _ := filterNew(items, cursor{}, seenWindow, true)
	items = append([]schema.Item{{ID: "new"}}, items...)
	kept, _, more := filterNew(items, parseCursor(next.dump()), seenWindow, false)
	if len(kept) != 1 || kept[0].ID != "new" || more {
		t.Fatalf("a changed undated list should fall back to the seen IDs: %v, %t", kept, more)
	}
}

func undatedItems(count int) []schema.Item {
	items := make([]schema.Item, count)
	for i := range items {
		items[i].ID = "item-" + strconv.Itoa(i)
	}
	return items
}
