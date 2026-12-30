package sys

import (
	"slices"
	"testing"
)

func TestSortedSysctlKeys(t *testing.T) {
	// The order in which the sysctls are supposed to be written.
	exp := []string{
		"net.ipv4.ip_forward",
		"net/ipv4/conf/all/forwarding",
		"net.ipv4.conf.all.accept_redirects",
		"net.ipv6.conf.all.disable_ipv6",
		"net/ipv6/conf/all/forwarding",
		"net.ipv4.conf.default.forwarding",
		"net.ipv6.conf.default.disable_ipv6",
		"kernel.shmmax",
		"net.core.somaxconn",
		"net.ipv4.conf.eth0.forwarding",
		"net.ipv4.ping_group_range",
		"net.ipv6.conf.a0.disable_ipv6",
		"net.ipv6.conf.allmulti0.disable_ipv6",
		"net.ipv6.conf.eth0.disable_ipv6",
		"net/ipv6/conf/a0/accept_ra",
	}
	sysctls := make(map[string]string, len(exp))
	for _, key := range exp {
		sysctls[key] = "1"
	}

	// Map iteration order is random, so try a few times.
	for range 20 {
		got := sortedSysctlKeys(sysctls)
		if !slices.Equal(got, exp) {
			t.Fatalf("wrong order:\n got %q\nwant %q", got, exp)
		}
	}
}
