package main

// Incremental cursor. **This is the easiest part of this plugin to get wrong**, so it gets its
// own file to spell things out.
//
// Timestamp alone: a second item published in the same second gets missed, and wire-style
// feeds commonly emit several items per second. ID set alone: the set grows without bound, and
// the cursor eventually balloons to tens of KB stuffed into a data table row.
//
// So the cursor combines "timestamp + recently seen ids":
//   - newer than the timestamp -> keep;
//   - same timestamp but id not seen before -> also keep (this is how same-second items are handled);
//   - id already seen -> drop (this is how duplicate deliveries are handled).
// Only the most recent N seen ids are kept — items older than this window already have an
// older timestamp and won't collide anymore.
// An undated feed can exceed that window. A checkpoint tracks how far the caller progressed
// through an unchanged ordered list of undated IDs.

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sokel-dev/sokel-official-plugins/feed/schema"
)

// seenWindow is how many ids the cursor retains. 50 is enough to cover "a batch published at
// the same instant" without blowing up the cursor size (50 x 8-char hash ≈ 500 bytes).
const seenWindow = 50
const undatedMarker = "undated:"

// The cursor's **on-disk shape** is `timestamp|idhash,idhash,…`, e.g.
//
//	2026-08-19T08:35:52Z|2ceab3c4,6bb9e374,682f560a
//
// It used to just dump JSON, which was semantically fine, but it has to land in a data table
// cell as a **string** and get shown on the debug console — so the screen filled with `\"`,
// with about 30% of a 147-character string being escape characters. This shape is short, needs
// no escaping, and lets a human see at a glance "where it's stuck" when something goes wrong.
// Old cursors (JSON starting with `{`) are still recognized, otherwise a workflow already
// running would treat it as "no cursor" and start over from scratch.
// An undated checkpoint uses a separate comma-delimited marker, leaving existing ID hashes intact.
type cursor struct {
	// T is the publish time of the newest item in this batch (RFC3339). If the source doesn't
	// provide a time, this is empty and dedup relies on item identities.
	T string `json:"t,omitempty"`
	// Seen holds short hashes of recently seen item ids. We store the hash, not the raw value —
	// some sources use a whole URL as the id.
	Seen []string `json:"seen,omitempty"`

	undatedDigest string
	undatedOffset int
}

func parseCursor(raw string) cursor {
	s := strings.TrimSpace(raw)
	if s == "" {
		return cursor{}
	}
	if strings.HasPrefix(s, "{") { // old shape: a whole JSON blob
		var c cursor
		if json.Unmarshal([]byte(s), &c) != nil {
			// An unrecognizable cursor is treated as "no cursor": better to push a few
			// extra items this round than to get the whole stream stuck.
			return cursor{}
		}
		return c
	}
	t, seen, _ := strings.Cut(s, "|")
	c := cursor{T: strings.TrimSpace(t)}
	for _, h := range strings.Split(seen, ",") {
		h = strings.TrimSpace(h)
		if checkpoint, ok := strings.CutPrefix(h, undatedMarker); ok {
			digest, rawOffset, _ := strings.Cut(checkpoint, ":")
			if offset, err := strconv.Atoi(rawOffset); digest != "" && err == nil && offset > 0 {
				c.undatedDigest, c.undatedOffset = digest, offset
			}
			continue
		}
		if h != "" {
			c.Seen = append(c.Seen, h)
		}
	}
	return c
}

func (c cursor) dump() string {
	if c.T == "" && len(c.Seen) == 0 && c.undatedDigest == "" {
		return ""
	}
	wire := c.T + "|" + strings.Join(c.Seen, ",")
	if c.undatedDigest != "" {
		if len(c.Seen) > 0 {
			wire += ","
		}
		wire += undatedMarker + c.undatedDigest + ":" + strconv.Itoa(c.undatedOffset)
	}
	return wire
}

func (c cursor) hasSeen(id string) bool {
	h := shortHash(id)
	for _, s := range c.Seen {
		if s == h {
			return true
		}
	}
	return false
}

// filterNew picks out items newer than the cursor, returns them **in ascending time order**,
// and computes the next cursor.
//
// The first fetch (empty cursor) does **not** backfill the entire history: it just records the
// current position and returns the most recent batch — connecting a feed that's been publishing
// for ten years would otherwise flood the workflow with thousands of items at once (same
// reasoning as the x/notion event source).
func filterNew(items []schema.Item, cur cursor, max int, firstRun bool) ([]schema.Item, cursor, bool) {
	sortByTime(items)

	firstUndated := sort.Search(len(items), func(i int) bool { return items[i].PublishedAt == "" })
	undated := items[firstUndated:]
	digest := fingerprintUndated(undated)
	start := 0
	if digest != "" && digest == cur.undatedDigest && cur.undatedOffset <= len(undated) {
		start = cur.undatedOffset
	}
	checkpoint := len(undated)
	hasMore := false
	kept := make([]schema.Item, 0, len(items))
	for i, it := range items {
		if i >= firstUndated && i-firstUndated < start {
			continue
		}
		if cur.hasSeen(it.ID) {
			continue
		}
		// **Only drop items strictly older than the cursor.** Items with the same
		// timestamp must not be dropped — wire-style feeds emit several items per second,
		// and the second item in the same second is deduped by the hasSeen check above,
		// not by the timestamp.
		if cur.T != "" && it.PublishedAt != "" && olderThan(it.PublishedAt, cur.T) {
			continue
		}
		if !firstRun && max > 0 && len(kept) == max {
			// Stop at the first unseen item after the page. Keep the previous undated
			// checkpoint if the page ends before reaching any undated items.
			checkpoint = start
			if i >= firstUndated {
				checkpoint = i - firstUndated
			}
			hasMore = true
			break
		}
		kept = append(kept, it)
	}

	if firstRun && max > 0 && len(kept) > max {
		// Take the newest dated items in chronological order. Fill any remaining
		// slots with undated items in their original source order.
		datedCount := sort.Search(len(kept), func(i int) bool { return kept[i].PublishedAt == "" })
		if datedCount >= max {
			kept = kept[datedCount-max : datedCount]
		} else {
			kept = kept[:max]
		}
	}
	if len(kept) == 0 {
		return kept, cur, hasMore
	}

	next := cur
	if digest != "" && checkpoint > 0 {
		next.undatedDigest, next.undatedOffset = digest, checkpoint
	}
	for _, it := range kept {
		if it.PublishedAt != "" && newerThan(it.PublishedAt, next.T) {
			next.T = it.PublishedAt
		}
		next.Seen = append(next.Seen, shortHash(it.ID))
	}
	if len(next.Seen) > seenWindow {
		next.Seen = next.Seen[len(next.Seen)-seenWindow:]
	}
	return kept, next, hasMore
}

func fingerprintUndated(items []schema.Item) string {
	if len(items) == 0 {
		return ""
	}
	digest := sha256.New()
	var length [binary.MaxVarintLen64]byte
	for _, item := range items {
		n := binary.PutUvarint(length[:], uint64(len(item.ID)))
		digest.Write(length[:n])
		io.WriteString(digest, item.ID)
	}
	return hex.EncodeToString(digest.Sum(nil)[:16])
}

// sortByTime sorts by publish time ascending and preserves source order among undated items.
func sortByTime(items []schema.Item) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i].PublishedAt, items[j].PublishedAt
		if a == "" || b == "" {
			return b == "" && a != ""
		}
		return a < b
	})
}

// olderThan reports whether a is strictly earlier than b.
func olderThan(a, b string) bool {
	if b == "" {
		return false
	}
	ta, ea := time.Parse(time.RFC3339, a)
	tb, eb := time.Parse(time.RFC3339, b)
	if ea == nil && eb == nil {
		return ta.Before(tb)
	}
	return a < b
}

func newerThan(a, b string) bool {
	if b == "" {
		return true
	}
	ta, ea := time.Parse(time.RFC3339, a)
	tb, eb := time.Parse(time.RFC3339, b)
	if ea == nil && eb == nil {
		return ta.After(tb)
	}
	return a > b // if parsing fails, fall back to string comparison — RFC3339's lexical order matches time order
}

func shortHash(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:4])
}
