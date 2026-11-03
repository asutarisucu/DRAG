package vpn

import (
	"bufio"
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/asutarisucu/DRAG/app/internal/store"
	"github.com/asutarisucu/DRAG/app/internal/vpn/cfone"
)

// 本物の Zero Trust の組織に端末を1つ登録し、Cloudflare の中から cdn-cgi/trace を読む。
// DRAG_TEST_CF_LINK に、ログインが済んだページの com.cloudflare.warp://…/auth?token=… を渡したときだけ動く。
// トークンはすぐ切れるので、写したらすぐ動かす。登録した端末は組織の端末の一覧に残る
func TestCloudflareRegister(t *testing.T) {
	link := os.Getenv("DRAG_TEST_CF_LINK")
	if link == "" {
		t.Skip("DRAG_TEST_CF_LINK が無い")
	}
	team, token, err := cfone.ParseCallback(link)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := cfone.Register(ctx, team, token)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("組織 %s、端末 %s、アドレス %s %s、つなぎ先 %s", s.Team, s.Device, s.Address4, s.Address6, s.Endpoint)

	tun, err := Open(ctx, store.VPN{Name: "test", Type: "cf", Config: s.String()}, "www.cloudflare.com")
	if err != nil {
		t.Fatal(err)
	}
	defer tun.Close()
	hc := &http.Client{Transport: &http.Transport{DialContext: tun.DialContext}}
	resp, err := hc.Get("https://www.cloudflare.com/cdn-cgi/trace")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	trace := map[string]string{}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok {
			trace[k] = v
		}
	}
	t.Logf("warp=%s gateway=%s colo=%s", trace["warp"], trace["gateway"], trace["colo"])
	if trace["warp"] == "off" || trace["warp"] == "" {
		t.Fatalf("Cloudflare の中を通っていません: warp=%q", trace["warp"])
	}
}
