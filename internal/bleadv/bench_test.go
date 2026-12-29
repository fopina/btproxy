package bleadv

import (
	"testing"

	"github.com/yuzi-co/btproxy/internal/ble"
)

// benchAdvert is a 30-byte iBeacon-style advertisement, the flags field first as most advertisements have it.
func benchAdvert() []byte {
	return []byte{0x02, 0x01, 0x06, 0x1a, 0xff, 0x4c, 0x00, 0x02, 0x15, 0xe2, 0xc5, 0x6d, 0xb5, 0xdf, 0xfb, 0x48,
		0xd2, 0xb0, 0x60, 0xd0, 0xf5, 0xa7, 0x10, 0x96, 0xe0, 0x00, 0x01, 0x00, 0x02, 0xc5}
}

// BenchmarkAllow measures the payload table on the advertisement path once Home Assistant has armed the proxy.
// miss: every advertisement new, against a full table, so each one evicts. hit: 64 devices repeating, each
// covered by its own entry. churn: 300 devices repeating, more than the table holds. cids: like miss, with the
// company id bytes varying too.
func BenchmarkAllow(b *testing.B) {
	b.Run("miss", func(b *testing.B) {
		t := New(Config{}, nil)
		t.Setup(0, nil, nil)
		data := benchAdvert()
		b.ReportAllocs()
		for i := 0; b.Loop(); i++ {
			data[26], data[27], data[28] = byte(i), byte(i>>8), byte(i>>16)
			t.Allow(ble.Advert{Addr: 0xF09E4A123400 | uint64(i&0xff), Data: data})
		}
	})
	b.Run("cids", func(b *testing.B) {
		t := New(Config{}, nil)
		t.Setup(0, nil, nil)
		data := benchAdvert()
		b.ReportAllocs()
		for i := 0; b.Loop(); i++ {
			data[2], data[3] = byte(i), byte(i>>4)
			data[26], data[27], data[28] = byte(i), byte(i>>8), byte(i>>16)
			t.Allow(ble.Advert{Addr: 0xF09E4A123400 | uint64(i&0xff), Data: data})
		}
	})
	for _, n := range []int{64, 300} {
		name := "hit"
		if n > maxDupe {
			name = "churn"
		}
		b.Run(name, func(b *testing.B) {
			t := New(Config{}, nil)
			t.Setup(0, nil, nil)
			data := make([][]byte, n)
			for i := range data {
				data[i] = benchAdvert()
				data[i][26], data[i][27] = byte(i), byte(i>>8)
			}
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				t.Allow(ble.Advert{Addr: uint64(i % n), Data: data[i%n]})
			}
		})
	}
}
