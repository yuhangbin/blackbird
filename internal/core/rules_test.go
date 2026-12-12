package core

import "testing"

func TestRouting(t *testing.T) {
	var rules RuleSet
	for _, line := range []string{
		"DOMAIN,private.Example.org,PROXY",
		"domain-suffix, .EXAMPLE.org., direct",
		"DOMAIN,only.test,DIRECT",
		"IP-CIDR,192.0.2.123/24,DIRECT",
		"IP-CIDR,2001:db8::/32,DIRECT",
	} {
		r, err := ParseRule(line)
		if err != nil {
			t.Fatal(err)
		}
		rules = append(rules, r)
	}
	for host, want := range map[string]Action{
		"private.example.org": Proxy, "example.org": Direct, "foo.EXAMPLE.org.": Direct, "notexample.org": Proxy,
		"other.test": Proxy, "only.test": Direct, "sub.only.test": Proxy, "192.0.2.23": Direct, "::ffff:192.0.2.55": Direct, "192.0.3.1": Proxy, "2001:db8::1": Direct, "2001:db9::1": Proxy,
	} {
		if got := rules.Route(Rules, host); got != want {
			t.Errorf("%s: %s, want %s", host, got, want)
		}
		if rules.Route(Global, host) != Proxy {
			t.Errorf("global leaked %s", host)
		}
		if action, rule := rules.match(DirectMode, host); action != Direct || rule != (Rule{}) {
			t.Errorf("direct mode used a rule or proxy for %s: %s %v", host, action, rule)
		}
	}
	for _, s := range []string{"DOMAIN,,DIRECT", "IP-CIDR,local,DIRECT", "MATCH,example.org,DIRECT", "DOMAIN,example.org,REJECT", "DOMAIN-SUFFIX,*.example.org,DIRECT"} {
		if _, err := ParseRule(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}
