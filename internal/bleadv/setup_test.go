package bleadv

import (
	"testing"

	"github.com/yuzi-co/btproxy/internal/ble"
)

// The ignored addresses are compared as numbers: the case they come in does not matter, and one that is not
// an address is skipped without hiding anything else.
func TestSetupParsesIgnoredAddresses(t *testing.T) {
	f := newFixture(t, nil)
	f.t.Setup(0, nil, []string{"aa:bb:cc:dd:ee:ff", "not a mac", "", "11:22:33:44:55"})
	if got := len(f.t.rules.macs); got != 1 {
		t.Fatalf("%d addresses kept, want 1", got)
	}
	if f.t.Allow(ble.Advert{Data: payload(t, "0eff7856aabb"), Addr: mac(t, "AA:BB:CC:DD:EE:FF")}) {
		t.Fatal("an advertisement of an address given in lower case was forwarded")
	}
	if !f.t.Allow(ble.Advert{Data: payload(t, "0eff7856aabb"), Addr: mac(t, "AA:BB:CC:DD:EE:FE")}) {
		t.Fatal("an advertisement of another address was dropped")
	}
}
