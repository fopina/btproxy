//go:build !nonoise

package api

import "testing"

// BenchmarkNoiseCipher measures sealing and opening one transport frame, as the writer and reader do per
// message.
func BenchmarkNoiseCipher(b *testing.B) {
	key := make([]byte, 32)
	send, recv := newNoiseCipher(key), newNoiseCipher(key)
	plain := make([]byte, 100)
	var ct, pt []byte
	b.ReportAllocs()
	for b.Loop() {
		ct = send.seal(ct[:0], nil, plain)
		var err error
		if pt, err = recv.open(pt[:0], nil, ct); err != nil {
			b.Fatal(err)
		}
	}
}
