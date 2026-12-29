package bleadv

import (
	"bytes"
	"encoding/binary"
	"time"
)

// dupe is the table of payloads heard within their ignore window, either because the proxy sent them itself or
// because they arrived a moment ago. A payload counts as already seen when it starts with one already in the
// table: devices re-send the same advertisement with the tail changing, and the component treats that as the
// same advertisement, so the proxy does too.
type dupe struct {
	entries []dupeEntry
	epoch   time.Time // what dupeEntry.due counts from: the first time see ran
}

type dupeEntry struct {
	payload  []byte
	head     uint64        // the first eight bytes of payload, or all of a shorter one, see covers
	mask     uint64        // which bytes of head are payload's
	deadline time.Time     // when the entry stops covering payloads, as given
	due      time.Duration // deadline as an offset from dupe.epoch, which is what the walks compare: quicker
}

// newDupeEntry stores a copy of payload: the caller's buffer is reused for the next advertisement.
func newDupeEntry(payload []byte, deadline time.Time, due time.Duration) dupeEntry {
	e := dupeEntry{payload: bytes.Clone(payload), head: head(payload), mask: ^uint64(0), deadline: deadline, due: due}
	if n := len(payload); n < 8 {
		e.mask = 1<<(8*n) - 1
	}
	return e
}

// head packs the first eight bytes of p, fewer if it is shorter, into a word: one compare then tells most
// entries that do not cover a payload from the ones that might, which is most of the walk of a full table.
func head(p []byte) uint64 {
	if len(p) >= 8 {
		return binary.LittleEndian.Uint64(p)
	}
	var h uint64
	for i, b := range p {
		h |= uint64(b) << (8 * i)
	}
	return h
}

// covers is covered(e.payload, p) for a p whose head is ph.
func (e *dupeEntry) covers(p []byte, ph uint64) bool {
	return len(e.payload) <= len(p) && (ph^e.head)&e.mask == 0 &&
		(len(e.payload) <= 8 || bytes.Equal(e.payload[8:], p[8:len(e.payload)]))
}

// has reports whether payload is covered by an entry whose window has not passed at now.
func (d *dupe) has(payload []byte, now time.Time) bool {
	ph, at := head(payload), now.Sub(d.epoch)
	for i := range d.entries {
		if d.entries[i].due > at && d.entries[i].covers(payload, ph) {
			return true
		}
	}
	return false
}

// add records payload until deadline. An entry that already covers it takes the later deadline instead of a
// second entry: the same advertisement heard again restarts its window rather than shadowing itself. A full
// table first drops the entries whose window has passed at now, then the one closest to its deadline.
func (d *dupe) add(payload []byte, deadline, now time.Time) { d.see(payload, deadline, now) }

// see is has and then add in one walk of the table, for the advertisement path, which runs it for every
// advertisement heard: it reports whether payload was covered at now, then records it until deadline.
func (d *dupe) see(payload []byte, deadline, now time.Time) (seen bool) {
	first := -1   // the first entry covering payload, live or not: the one add extends
	closest := -1 // the live entry closest to its deadline, the one a full table drops
	expired := 0
	ph := head(payload)
	if d.epoch.IsZero() {
		d.epoch = now
	}
	at, due := now.Sub(d.epoch), deadline.Sub(d.epoch)
	for i := range d.entries {
		e := &d.entries[i]
		live := e.due > at
		if e.covers(payload, ph) {
			seen = seen || live
			if first < 0 {
				first = i
			}
			if seen {
				break // the answer and the entry to extend are both known
			}
			continue
		}
		switch {
		case first >= 0: // nothing goes in, so only a live entry covering payload matters now
		case !live:
			expired++
		case closest < 0 || e.due < d.entries[closest].due:
			closest = i
		}
	}
	if first >= 0 {
		if e := &d.entries[first]; e.due <= at || due > e.due {
			e.deadline, e.due = deadline, due
		}
		return seen
	}
	if len(d.entries) >= maxDupe {
		if expired > 0 {
			d.expire(now) // that leaves room: nothing live has to go
		} else {
			last := len(d.entries) - 1
			d.entries[closest] = d.entries[last]
			d.entries[last] = dupeEntry{}
			d.entries = d.entries[:last]
		}
	}
	d.entries = append(d.entries, newDupeEntry(payload, deadline, due))
	return seen
}

// expire drops the entries whose window has passed.
func (d *dupe) expire(now time.Time) {
	at := now.Sub(d.epoch)
	kept := d.entries[:0]
	for _, e := range d.entries {
		if e.due > at {
			kept = append(kept, e)
		}
	}
	for i := len(kept); i < len(d.entries); i++ {
		d.entries[i] = dupeEntry{} // let the payload go
	}
	d.entries = kept
}

// len reports how many entries the table holds, for the status file and the tests.
func (d *dupe) len() int { return len(d.entries) }

// covered reports whether stored is a prefix of payload. The other way round does not count: a longer
// advertisement already seen does not cover the shorter one that shares its start, because the shorter one
// carries its own last bytes.
func covered(stored, payload []byte) bool {
	return len(stored) <= len(payload) && bytes.Equal(stored, payload[:len(stored)])
}
