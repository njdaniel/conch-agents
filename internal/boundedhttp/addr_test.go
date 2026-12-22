package boundedhttp

import (
	"net/netip"
	"testing"
)

func TestAddresses(t *testing.T) {
	const (
		local     = "local"
		public    = "public"
		forbidden = "forbidden"
	)
	for addr, want := range map[string]string{
		"127.0.0.1":       local,
		"127.9.9.9":       local,
		"10.0.0.1":        local,
		"172.16.0.1":      local,
		"172.31.255.255":  local,
		"192.168.1.1":     local,
		"8.8.8.8":         public,
		"172.32.0.1":      public,
		"100.64.0.1":      public, // shared address space isn't private
		"0.0.0.0":         forbidden,
		"0.1.2.3":         forbidden,
		"169.254.1.1":     forbidden,
		"169.254.169.254": forbidden,
		"168.63.129.16":   forbidden,
		"100.100.100.200": forbidden,
		"192.0.0.192":     forbidden,
		"224.0.0.1":       forbidden,
		"255.255.255.255": forbidden,

		"::1":                      local,
		"fc00::1":                  local,
		"fd12:3456::1":             local,
		"fd12:3456::1%eth0":        local,
		"2606:4700::1":             public,
		"fec0::1":                  public,
		"::":                       forbidden,
		"fe80::1":                  forbidden,
		"fe80::1%eth0":             forbidden,
		"ff02::1":                  forbidden,
		"fd00:ec2::254":            forbidden,
		"fd00:ec2::254%eth0":       forbidden,
		"fd20:ce::254":             forbidden,
		"fd00:c1::a9fe:a9fe":       forbidden,
		"fd00:c1::1":               local,
		"fd00:42::42":              forbidden,
		"fd00:42::43":              local,
		"fd00:a9fe:a9fe::1":        forbidden,
		"fd00:100:100:100::200":    forbidden,
		"64:ff9b:1::a9fe:a9fe":     forbidden,
		"64:ff9b:1:a9fe:a9:fe00::": forbidden, // the same, placed for a /48
		"64:ff9b:2::1":             public,
		"::ffff:0:a9fe:a9fe":       forbidden,
		"::ffff:0:808:808":         public,
		"64:ff9b::a9fe:a9fe":       forbidden, // 169.254.169.254 through NAT64
		"64:ff9b::808:808":         public,
		"64:ff9b::7f00:1":          public, // never local, whatever is inside
		"2002:a9fe:a9fe::1":        forbidden,
		"2002:808:808::1":          public,
		"::169.254.169.254":        forbidden,
		"::ffff:127.0.0.1":         local,
		"::ffff:10.0.0.1":          local,
		"::ffff:8.8.8.8":           public,
		"::ffff:0.0.0.0":           forbidden,
		"::ffff:169.254.1.1":       forbidden,
		"::ffff:a9fe:a9fe":         forbidden,
		"::ffff:100.100.100.200":   forbidden,
	} {
		a := netip.MustParseAddr(addr)
		got := public
		if IsForbidden(a) {
			got = forbidden
		} else if IsLocal(a) {
			got = local
		}
		if got != want {
			t.Errorf("%s is %s, want %s", addr, got, want)
		}
		if IsForbidden(a) && IsLocal(a) {
			t.Errorf("%s is both forbidden and local", addr)
		}
	}
	if !IsForbidden(netip.Addr{}) || IsLocal(netip.Addr{}) {
		t.Error("the zero address must be forbidden")
	}
}
