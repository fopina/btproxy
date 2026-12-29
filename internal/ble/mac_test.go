package ble

import (
	"fmt"
	"testing"
)

func TestFormatMAC(t *testing.T) {
	for _, a := range []uint64{0, 0x8C688BE089B5, 0xFFFFFFFFFFFF, 0x0A0B0C0D0E0F, 0x123456789ABCDEF} {
		want := fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X",
			byte(a>>40), byte(a>>32), byte(a>>24), byte(a>>16), byte(a>>8), byte(a))
		if got := FormatMAC(a); got != want {
			t.Errorf("FormatMAC(%#x) = %q, want %q", a, got, want)
		}
		if got := string(AppendMAC([]byte("x="), a)); got != "x="+want {
			t.Errorf("AppendMAC(%#x) = %q, want %q", a, got, "x="+want)
		}
		if back, err := ParseMAC(want); err != nil || back != a&0xFFFFFFFFFFFF {
			t.Errorf("ParseMAC(%q) = %#x, %v", want, back, err)
		}
	}
}

func BenchmarkFormatMAC(b *testing.B) {
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		_ = FormatMAC(0xF09E4A123400 | uint64(i&0xff))
	}
}
