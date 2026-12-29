package api

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/yuzi-co/btproxy/internal/ble"
)

// encAdvEventRef is encAdvEvent as first written, field by field with enc.
func encAdvEventRef(a ble.Advert) []byte {
	var m enc
	m.str(1, advEventService)
	for _, kv := range [2][2]string{
		{"raw", strings.ToUpper(hex.EncodeToString(a.Data))},
		{"orig", ble.FormatMAC(a.Addr)},
	} {
		var e enc
		e.str(1, kv[0])
		e.str(2, kv[1])
		m.msg(2, e.b)
	}
	m.bool(5, true)
	return m.b
}

// encAdvEvent encodes into one buffer of the size it computes: the bytes must be what enc produced, for every
// payload length up to past the 127 bytes where a length takes two bytes, and in one allocation.
func TestEncAdvEventMatchesEnc(t *testing.T) {
	data := make([]byte, 140)
	for i := range data {
		data[i] = byte(i * 37)
	}
	for n := 0; n <= len(data); n++ {
		a := ble.Advert{Addr: 0xF09E4A12AB00 | uint64(n), Data: data[:n]}
		got, want := encAdvEvent(a), encAdvEventRef(a)
		if !bytes.Equal(got, want) {
			t.Fatalf("%d bytes: got %x, want %x", n, got, want)
		}
		if len(got) != cap(got) {
			t.Fatalf("%d bytes: buffer of %d for %d", n, cap(got), len(got))
		}
	}
	a := ble.Advert{Addr: 0xF09E4A123400, Data: data[:31]}
	if n := testing.AllocsPerRun(100, func() { encAdvEvent(a) }); n != 1 {
		t.Fatalf("%v allocations, want 1", n)
	}
}
