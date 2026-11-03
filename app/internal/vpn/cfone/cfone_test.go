package cfone

import "testing"

func TestParseCallback(t *testing.T) {
	team, token, err := ParseCallback("com.cloudflare.warp://acme.cloudflareaccess.com/auth?token=abc.def")
	if err != nil || team != "acme" || token != "abc.def" {
		t.Fatalf("%q %q %v", team, token, err)
	}
	for _, s := range []string{
		"https://acme.cloudflareaccess.com/auth?token=x",
		"com.cloudflare.warp://acme.example.com/auth?token=x",
		"com.cloudflare.warp://acme.cloudflareaccess.com/auth",
		"com.cloudflare.warp://acme.cloudflareaccess.com/other?token=x",
	} {
		if _, _, err := ParseCallback(s); err == nil {
			t.Errorf("%q を読めてしまう", s)
		}
	}
}

func TestWireGuardEndpoint(t *testing.T) {
	for _, c := range []struct {
		host, v4, v6 string
		ports        []int
		want         string
	}{
		// acecore の登録の返事と同じ形
		{"engage.cloudflareclient.com:2408", "162.159.193.3:0", "[2606:4700:100::a29f:c103]:0", []int{2408, 500, 1701, 4500}, "162.159.193.3:2408"},
		{"", "162.159.192.1:0", "", nil, "162.159.192.1:2408"},
		{"", "", "[2606:4700:d0::a29f:c001]:0", []int{500}, "[2606:4700:d0::a29f:c001]:500"},
		{"engage.cloudflareclient.com:2408", "", "", nil, "engage.cloudflareclient.com:2408"},
	} {
		got, err := wireGuardEndpoint(c.host, c.v4, c.v6, c.ports)
		if err != nil || got != c.want {
			t.Errorf("%+v: %q %v", c, got, err)
		}
	}
	if _, err := wireGuardEndpoint("", "", "", nil); err == nil {
		t.Error("つなぎ先が無いのに通る")
	}
}
