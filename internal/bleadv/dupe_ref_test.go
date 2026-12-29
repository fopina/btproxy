package bleadv

import (
	"bytes"
	"math/rand/v2"
	"testing"
	"time"
)

// refDupe is the payload table as first written, one walk per step: has, then add with its expiry and its
// search for the entry closest to its deadline. dupe.see must answer as it does and keep the same entries in
// the same order, ties and eviction included.
type refDupe struct{ entries []dupeEntry }

// live tells whether e still covers payloads at now.
func live(e dupeEntry, now time.Time) bool { return now.Before(e.deadline) }

func (d *refDupe) has(payload []byte, now time.Time) bool {
	for _, e := range d.entries {
		if live(e, now) && covered(e.payload, payload) {
			return true
		}
	}
	return false
}

func (d *refDupe) add(payload []byte, deadline, now time.Time) {
	for i := range d.entries {
		if covered(d.entries[i].payload, payload) {
			if !live(d.entries[i], now) || deadline.After(d.entries[i].deadline) {
				d.entries[i].deadline = deadline
			}
			return
		}
	}
	if len(d.entries) >= maxDupe {
		kept := d.entries[:0]
		for _, e := range d.entries {
			if live(e, now) {
				kept = append(kept, e)
			}
		}
		d.entries = kept
	}
	if len(d.entries) >= maxDupe {
		first := 0
		for i := range d.entries {
			if d.entries[i].deadline.Before(d.entries[first].deadline) {
				first = i
			}
		}
		d.entries[first] = d.entries[len(d.entries)-1]
		d.entries = d.entries[:len(d.entries)-1]
	}
	d.entries = append(d.entries, dupeEntry{payload: bytes.Clone(payload), deadline: deadline})
}

// TestDupeSeeMatchesReference runs random traffic through dupe.see and the reference: short and long payloads
// sharing prefixes, deadlines that tie, a clock that lets entries expire, and more payloads than the table
// holds. After every step both must agree on the answer and on every entry, in order.
func TestDupeSeeMatchesReference(t *testing.T) {
	for seed := range uint64(8) {
		rng := rand.New(rand.NewPCG(seed, seed*7+1))
		var d dupe
		var ref refDupe
		now := time.Unix(1e9, 0)
		tick := 50
		if seed%2 == 0 {
			tick = 1000
		}
		for step := range 5000 {
			n := 1 + rng.IntN(8)
			if rng.IntN(4) == 0 {
				n = 1 + rng.IntN(3) // stored prefixes shorter than a company id
			}
			p := make([]byte, n)
			for i := range p {
				p[i] = byte(rng.IntN(3)) // few values, so prefixes are shared often
			}
			if rng.IntN(3) == 0 {
				p[0] = byte(rng.IntN(256)) // and many distinct ones too, to fill the table
				if n > 2 {
					p[2] = byte(rng.IntN(256))
				}
			}
			deadline := now.Add(time.Duration(rng.IntN(4)) * time.Second) // zero: due at once; ties are common
			want := ref.has(p, now)
			ref.add(p, deadline, now)
			if got := d.see(p, deadline, now); got != want {
				t.Fatalf("seed %d step %d: see(%x) = %v, reference %v", seed, step, p, got, want)
			}
			if len(d.entries) != len(ref.entries) {
				t.Fatalf("seed %d step %d: %d entries, reference %d", seed, step, len(d.entries), len(ref.entries))
			}
			for i := range d.entries {
				if !bytes.Equal(d.entries[i].payload, ref.entries[i].payload) ||
					!d.entries[i].deadline.Equal(ref.entries[i].deadline) {
					t.Fatalf("seed %d step %d: entry %d is %x until %v, reference %x until %v", seed, step, i,
						d.entries[i].payload, d.entries[i].deadline, ref.entries[i].payload, ref.entries[i].deadline)
				}
			}
			// Half the seeds move the clock seldom, so the table fills and evicts with nothing expired.
			if rng.IntN(tick) == 0 {
				now = now.Add(time.Duration(rng.IntN(3000)) * time.Millisecond)
			}
		}
	}
}
