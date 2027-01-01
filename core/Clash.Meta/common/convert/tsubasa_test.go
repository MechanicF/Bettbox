package convert

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestParseTsubasaLinkOfficialFormat(t *testing.T) {
	proxy, err := ParseTsubasaLink("tsubasa://fake-pass@example.com:15300?obfs=tls&ip=10.9.0.0/24#Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"name": "Tokyo", "type": "tsubasa", "server": "example.com",
		"port": 15300, "password": "fake-pass", "obfs": "tls",
		"udp": true, "paths": 4, "fec": true, "harq": true, "streams": true,
	}
	for key, value := range want {
		if proxy[key] != value {
			t.Errorf("%s = %v, want %v (proxy=%v)", key, proxy[key], value, proxy)
		}
	}
	if _, ok := proxy["ip"]; ok {
		t.Errorf("ip must not be mapped into the streams outbound: %v", proxy)
	}
}

func TestParseTsubasaLinkBoundaries(t *testing.T) {
	cases := []struct {
		link string
		want map[string]any
	}{
		// Percent-encoded password and node name.
		{"tsubasa://p%40ss%3Aw%2Frd@example.com:15300#%E4%B8%9C%E4%BA%AC",
			map[string]any{"password": "p@ss:w/rd", "name": "东京"}},
		// user:pass userinfo joins with a colon, as the official parser does.
		{"tsubasa://user:secret@example.com:15300",
			map[string]any{"password": "user:secret", "name": "example.com:15300"}},
		// Missing port defaults to the official server port.
		{"tsubasa://fake@example.com#NoPort",
			map[string]any{"port": 15300, "server": "example.com"}},
		// IPv6 literal, with and without port.
		{"tsubasa://fake@[2001:db8::1]:15300#V6",
			map[string]any{"server": "2001:db8::1", "port": 15300}},
		{"tsubasa://fake@[2001:db8::1]#V6NoPort",
			map[string]any{"server": "2001:db8::1", "port": 15300}},
		// Scheme, keys and values are case-insensitive.
		{"TSUBASA://fake@Example.COM:15300?OBFS=TLS#Case",
			map[string]any{"server": "Example.COM", "obfs": "tls"}},
		// obfs=none means OFF in link semantics: key omitted, not "none".
		{"tsubasa://fake@example.com:15300?obfs=none#Plain",
			map[string]any{"name": "Plain"}},
		// look=quic with sni maps to look/look-name.
		{"tsubasa://fake@example.com:15300?look=quic&sni=www.example.org#Look",
			map[string]any{"look": "quic", "look-name": "www.example.org"}},
		// Panel extras: tuning params honored, unknown params ignored.
		{"tsubasa://fake@example.com:15300?obfs=tls&paths=8&fec=false&harq=0&streams=true&udp=false&slugger=xyz&token=abc#Panel",
			map[string]any{"paths": 8, "fec": false, "harq": false, "udp": false}},
		// Out-of-range tuning values fall back to defaults, not an error.
		{"tsubasa://fake@example.com:15300?paths=99&fec=maybe#BadTuning",
			map[string]any{"paths": 4, "fec": true}},
	}
	for _, tc := range cases {
		proxy, err := ParseTsubasaLink(tc.link)
		if err != nil {
			t.Errorf("%s: %v", tc.link, err)
			continue
		}
		for key, value := range tc.want {
			if proxy[key] != value {
				t.Errorf("%s: %s = %v, want %v", tc.link, key, proxy[key], value)
			}
		}
		if strings.Contains(tc.link, "obfs=none") {
			if _, ok := proxy["obfs"]; ok {
				t.Errorf("obfs=none link must omit obfs key: %v", proxy)
			}
		}
	}
}

func TestParseTsubasaLinkRejected(t *testing.T) {
	for _, link := range []string{
		"tsubasa://example.com:15300#NoPassword",
		"tsubasa://fake@:15300#NoHost",
		"tsubasa://fake@example.com:70000#BadPort",
		"tsubasa://fake@example.com:15300?transport=faketcp#FakeTCP",
		"tsubasa://fake@example.com:15300?transport=quic#BadTransport",
		"tsubasa://fake@example.com:15300?obfs=bogus#BadObfs",
		"tsubasa://fake@example.com:15300?look=quic#LookNoSNI",
		"tsubasa://fake@example.com:15300?look=quic&sni=a.example&obfs=tls#Both",
		"tsubasa://fake@example.com:15300?via=chainpass#Chain",
		"tsubasa://fake@example.com:15300?also=host.example.com#AlsoHost",
		"tsubasa://fake@example.com:15300?also=192.0.2.1:70000#AlsoBadPort",
		"https://example.com/sub",
	} {
		if proxy, err := ParseTsubasaLink(link); err == nil {
			t.Errorf("%s: expected error, got %v", link, proxy)
		}
	}
}

func TestConvertsV2RayTsubasaSubscription(t *testing.T) {
	body := strings.Join([]string{
		"tsubasa://fake-a@a.example.com:15300?obfs=tls&ip=10.9.0.0/24#NodeA",
		"tsubasa://fake-b@b.example.com#NodeB",
		"tsubasa://fake-c@c.example.com:15300?transport=faketcp#Skipped",
		"not a link",
		"tsubasa://fake-d@a.example.com:15300?obfs=tls#NodeA",
	}, "\n")
	for _, input := range []string{body, base64.StdEncoding.EncodeToString([]byte(body))} {
		proxies, err := ConvertsV2Ray([]byte(input))
		if err != nil {
			t.Fatal(err)
		}
		if len(proxies) != 3 {
			t.Fatalf("got %d proxies, want 3 (bad lines skipped): %v", len(proxies), proxies)
		}
		names := []string{proxies[0]["name"].(string), proxies[1]["name"].(string), proxies[2]["name"].(string)}
		if names[0] != "NodeA" || names[1] != "NodeB" || names[2] == "NodeA" {
			t.Errorf("names = %v, want NodeA/NodeB/unique", names)
		}
		if proxies[1]["port"] != 15300 {
			t.Errorf("default port = %v, want 15300", proxies[1]["port"])
		}
	}
}

func TestParseTsubasaLinkAlso(t *testing.T) {
	proxy, err := ParseTsubasaLink("tsubasa://fake@example.com:52252?look=quic&sni=www.example.org&also=2001:db8::7,192.0.2.1:52253,[2001:db8::8]:52254#Dual")
	if err != nil {
		t.Fatal(err)
	}
	also, ok := proxy["also"].([]string)
	if !ok || len(also) != 3 || also[0] != "2001:db8::7" || also[1] != "192.0.2.1:52253" || also[2] != "[2001:db8::8]:52254" {
		t.Errorf("also = %v, want 3 entries preserved", proxy["also"])
	}
}
