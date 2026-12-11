package winrt

import (
	"errors"
	"testing"

	"github.com/yuzi-co/btproxy/internal/ble"
)

func TestSortServices(t *testing.T) {
	s := []ble.Service{
		{Handle: 20, Characteristics: []ble.Characteristic{{Handle: 24}, {Handle: 22, Descriptors: []ble.Descriptor{{Handle: 27}, {Handle: 23}}}}},
		{Handle: 1},
	}
	sortServices(s)
	if s[0].Handle != 1 || s[1].Characteristics[0].Handle != 22 || s[1].Characteristics[0].Descriptors[0].Handle != 23 {
		t.Fatalf("not sorted: %+v", s)
	}
}

func TestAdvertRSSI(t *testing.T) {
	for _, c := range []struct {
		in   int16
		err  error
		want int8
	}{
		{-77, nil, -77},
		{-126, nil, -126},
		{20, nil, 20},
		{-127, nil, 0},
		{-128, nil, 0},
		{127, nil, 0},
		{-60, errors.New("no reading"), 0},
	} {
		if got := advertRSSI(c.in, c.err); got != c.want {
			t.Errorf("advertRSSI(%d, %v) = %d, want %d", c.in, c.err, got, c.want)
		}
	}
}
