package vpn

import (
	"context"
	"errors"
	"fmt"
	"net/netip"

	"github.com/asutarisucu/DRAG/app/internal/store"
	"github.com/asutarisucu/DRAG/app/internal/vpn/cfone"
)

// cfTunnel は、Cloudflare One の組織に登録した端末として、Cloudflare に WireGuard でつないだもの
type cfTunnel struct {
	*wgTunnel
	sum Summary
}

func (t *cfTunnel) Summary() Summary { return t.sum }

// cloudflareConfig は、登録で受け取った設定を WireGuard の設定にする。
// MTU と通す範囲は wgcf@v2.3.1 wireguard/profile.go と同じ。DNS は PC の DNS を使う
func cloudflareConfig(s cfone.Saved) (*wgConfig, error) {
	key, err := wgKey(s.Key)
	if err != nil {
		return nil, err
	}
	peer, err := wgKey(s.Peer)
	if err != nil {
		return nil, err
	}
	c := &wgConfig{key: key, mtu: 1280}
	for _, a := range []string{s.Address4, s.Address6} {
		if a == "" {
			continue
		}
		p, err := parsePrefixOrAddr(a)
		if err != nil {
			return nil, fmt.Errorf("この PC のアドレスを読めません: %s", a)
		}
		c.addrs = append(c.addrs, p.Addr())
	}
	c.peers = []wgPeer{{
		key:      peer,
		endpoint: s.Endpoint,
		allowed:  []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0")},
	}}
	return c, nil
}

func checkCloudflare(v store.VPN) (Summary, error) {
	s, err := cfone.Parse(v.Config)
	if err != nil {
		return Summary{}, errors.New("ブラウザで Cloudflare One にログインしてください")
	}
	return Summary{Target: s.Team, Address: s.Address4}, nil
}

func openCloudflare(ctx context.Context, v store.VPN, target string) (Tunnel, error) {
	s, err := cfone.Parse(v.Config)
	if err != nil {
		return nil, err
	}
	c, err := cloudflareConfig(s)
	if err != nil {
		return nil, err
	}
	t, err := startWireGuard(ctx, c, target)
	if err != nil {
		// 組織の端末プロファイルの通信方式は、登録の API の返事に入っていない
		return nil, fmt.Errorf("%w。組織の端末プロファイルの通信方式が WireGuard か確かめてください", err)
	}
	return &cfTunnel{wgTunnel: t, sum: Summary{Target: s.Team, Address: s.Address4, Routes: "0.0.0.0/0, ::/0"}}, nil
}
