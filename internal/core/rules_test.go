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
		if action, rule := rules.match(DirectMode, host, nil); action != Direct || rule != (Rule{}) {
			t.Errorf("direct mode used a rule or proxy for %s: %s %v", host, action, rule)
		}
	}
	for _, s := range []string{"DOMAIN,,DIRECT", "IP-CIDR,local,DIRECT", "MATCH,example.org,DIRECT", "DOMAIN,example.org,REJECT", "DOMAIN-SUFFIX,*.example.org,DIRECT"} {
		if _, err := ParseRule(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestDefaultRulesAndUserPriority(t *testing.T) {
	for _, test := range []struct{ host, kind string }{
		{"www.Baidu.com.", "GEOSITE"}, {"baidu.com", "GEOSITE"}, {"news.qq.com", "GEOSITE"},
		{"223.5.5.5", "GEOIP"}, {"::ffff:114.114.114.114", "GEOIP"}, {"240e::1", "GEOIP"},
		{"10.22.33.44", "PRIVATE"}, {"127.0.0.1", "PRIVATE"}, {"169.254.1.1", "PRIVATE"},
		{"192.168.1.1", "PRIVATE"}, {"172.31.255.254", "PRIVATE"}, {"::1", "PRIVATE"}, {"fd00::1", "PRIVATE"}, {"fe80::1", "PRIVATE"},
		{"localhost.", "PRIVATE"}, {"service.Localhost", "PRIVATE"}, {"printer.local", "PRIVATE"}, {"router.home.arpa", "PRIVATE"},
		{"localhost.example.org", ""}, {"baidu.com.example.org", ""}, {"www.example.com", ""}, {"8.8.8.8", ""}, {"2001:db8::1", ""},
	} {
		var rules RuleSet
		want := Direct
		if test.kind == "" {
			want = Proxy
		}
		if action, rule := rules.match(Rules, test.host, nil); action != want || rule.Type != test.kind {
			t.Errorf("%s got %s %v", test.host, action, rule)
		}
		if rules.Route(Global, test.host) != Proxy {
			t.Errorf("global leaked %s", test.host)
		}
	}
	overrides := RuleSet{
		{"DOMAIN", "www.baidu.com", Proxy}, {"DOMAIN-SUFFIX", "baidu.com", Direct},
		{"IP-CIDR", "223.5.5.0/24", Proxy}, {"IP-CIDR", "127.0.0.0/8", Proxy},
		{"DOMAIN-SUFFIX", "local", Proxy}, {"DOMAIN", "example.org", Direct},
	}
	for i, host := range []string{"www.baidu.com", "baidu.com", "223.5.5.5", "127.0.0.1", "router.local", "example.org"} {
		if a, r := overrides.match(Rules, host, nil); a != overrides[i].Action || r != overrides[i] {
			t.Errorf("override %s: %v %s", host, r, a)
		}
	}
	// A CIDR that matches every IPv4 address cannot cause local DNS resolution.
	if (RuleSet{{"IP-CIDR", "0.0.0.0/0", Direct}}).Route(Rules, "example.org") != Proxy {
		t.Fatal("domain matched an IP-only rule")
	}
}
