// Package cfone は、Cloudflare One Client (旧 WARP) と同じ手順で、DRAG を Zero Trust の組織の端末の1つとして登録する。
// 登録の API は公開されていないので、次の2つが使っている形に合わせている。
// github.com/Diniboy1123/usque@v4.2.1 api/cloudflare.go、internal/consts.go
// github.com/ViRb3/wgcf@v2.3.1 cloudflare/api.go (WireGuardEndpoint)
package cfone

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/curve25519"
)

const (
	regURL = "https://api.cloudflareclient.com/v0a4471/reg"
	// Scheme は、ログインが済んだページが公式のアプリへトークンを渡すリンクの形
	Scheme = "com.cloudflare.warp"
)

// Saved は保存する中身。Token は登録した端末で API を呼ぶときに使う
type Saved struct {
	Team     string `json:"team"`
	Device   string `json:"device"`
	Token    string `json:"token"`
	Key      string `json:"key"` // WireGuard の秘密鍵 (base64)
	Address4 string `json:"address4"`
	Address6 string `json:"address6"`
	Peer     string `json:"peer"`     // Cloudflare の側の公開鍵 (base64)
	Endpoint string `json:"endpoint"` // host:port
}

// Parse は保存した中身を読む
func Parse(config string) (Saved, error) {
	var s Saved
	if err := json.Unmarshal([]byte(config), &s); err != nil || s.Key == "" || s.Peer == "" || s.Endpoint == "" {
		return Saved{}, errors.New("Cloudflare One の登録の情報を読めません")
	}
	return s, nil
}

func (s Saved) String() string {
	b, _ := json.Marshal(s)
	return string(b)
}

var teamName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// CheckTeam は、組織の名前 (チーム名) の形を確かめ、Cloudflare にその組織があるかを確かめる
func CheckTeam(ctx context.Context, team string) error {
	if !teamName.MatchString(team) {
		return errors.New("組織の名前は、英小文字と数字とハイフンで入れてください")
	}
	// 公式の資料が、組織があるかを確かめるのに使っている URL
	req, err := http.NewRequestWithContext(ctx, "GET", "https://"+team+".cloudflareaccess.com/cdn-cgi/access/certs", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("Cloudflare につながりません: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("組織 %s が見つかりません", team)
	}
	return nil
}

// LoginURL は、ブラウザで開く組織のログインのページ
func LoginURL(team string) string {
	return "https://" + team + ".cloudflareaccess.com/warp"
}

// ParseCallback は、ログインが済んだページが開くリンク
// (com.cloudflare.warp://<組織>.cloudflareaccess.com/auth?token=...) から、組織の名前とトークンを取り出す
func ParseCallback(raw string) (team, token string, err error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != Scheme || u.Path != "/auth" {
		return "", "", errors.New("Cloudflare One のログインのリンクではありません")
	}
	team, ok := strings.CutSuffix(u.Hostname(), ".cloudflareaccess.com")
	token = u.Query().Get("token")
	if !ok || team == "" || token == "" {
		return "", "", errors.New("Cloudflare One のログインのリンクを読めません")
	}
	return team, token, nil
}

// regRequest と regResponse は、usque@v4.2.1 models/register.go の Registration と AccountData のうち使うところ
type regRequest struct {
	Key       string `json:"key"`
	InstallID string `json:"install_id"`
	FcmToken  string `json:"fcm_token"`
	Tos       string `json:"tos"`
	Model     string `json:"model"`
	Serial    string `json:"serial_number"`
	OsVersion string `json:"os_version"`
	KeyType   string `json:"key_type"`
	TunType   string `json:"tunnel_type"`
	Locale    string `json:"locale"`
}

type regResponse struct {
	ID     string `json:"id"`
	Token  string `json:"token"`
	Config struct {
		Peers []struct {
			PublicKey string `json:"public_key"`
			Endpoint  struct {
				V4    string `json:"v4"`
				V6    string `json:"v6"`
				Host  string `json:"host"`
				Ports []int  `json:"ports"`
			} `json:"endpoint"`
		} `json:"peers"`
		Interface struct {
			Addresses struct {
				V4 string `json:"v4"`
				V6 string `json:"v6"`
			} `json:"addresses"`
		} `json:"interface"`
	} `json:"config"`
}

// Register は、ログインで得たトークンで、新しい WireGuard の鍵を組織の端末として登録する
func Register(ctx context.Context, team, token string) (Saved, error) {
	var priv [32]byte
	if _, err := rand.Read(priv[:]); err != nil {
		return Saved{}, err
	}
	pub, err := curve25519.X25519(priv[:], curve25519.Basepoint)
	if err != nil {
		return Saved{}, err
	}
	serial := make([]byte, 8)
	rand.Read(serial)
	body, _ := json.Marshal(regRequest{
		Key:     base64.StdEncoding.EncodeToString(pub),
		Tos:     time.Now().Format("2006-01-02T15:04:05.000-07:00"),
		Model:   "PC",
		Serial:  hex.EncodeToString(serial),
		KeyType: "curve25519",
		TunType: "wireguard",
		Locale:  "en_US",
	})
	req, err := http.NewRequestWithContext(ctx, "POST", regURL, bytes.NewReader(body))
	if err != nil {
		return Saved{}, err
	}
	req.Header.Set("User-Agent", "WARP for Android")
	req.Header.Set("CF-Client-Version", "a-6.35-4471")
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("CF-Access-Jwt-Assertion", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return Saved{}, fmt.Errorf("Cloudflare につながりません: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return Saved{}, errors.New("ログインの期限が切れました。もう一度ログインしてください")
	case resp.StatusCode != http.StatusOK:
		return Saved{}, fmt.Errorf("端末を登録できません (%s): %s", resp.Status, strings.TrimSpace(string(b)))
	}
	var r regResponse
	if err := json.Unmarshal(b, &r); err != nil {
		return Saved{}, fmt.Errorf("登録の返事を読めません: %w", err)
	}
	if len(r.Config.Peers) == 0 || r.Config.Interface.Addresses.V4 == "" {
		return Saved{}, errors.New("登録の返事に WireGuard の設定がありません")
	}
	p := r.Config.Peers[0]
	endpoint, err := wireGuardEndpoint(p.Endpoint.Host, p.Endpoint.V4, p.Endpoint.V6, p.Endpoint.Ports)
	if err != nil {
		return Saved{}, err
	}
	return Saved{
		Team:     team,
		Device:   r.ID,
		Token:    r.Token,
		Key:      base64.StdEncoding.EncodeToString(priv[:]),
		Address4: r.Config.Interface.Addresses.V4,
		Address6: r.Config.Interface.Addresses.V6,
		Peer:     p.PublicKey,
		Endpoint: endpoint,
	}, nil
}

// wireGuardEndpoint は、v4 か v6 のアドレスに ports の最初のポート (無ければ 2408) を付ける。
// wgcf@v2.3.1 の WireGuardEndpoint は host を先に使うが、Zero Trust の端末では host の
// engage.cloudflareclient.com から鍵の交換の返事が来なかった (2026-11-03、組織 acecore)。
// 公式のアプリ (2026.8) の conf.json の endpoints も v4 のアドレスに 2408 を付けたものだった
func wireGuardEndpoint(host, v4, v6 string, ports []int) (string, error) {
	addr := v4
	if addr == "" {
		addr = v6
	}
	if addr == "" {
		if host != "" {
			return host, nil
		}
		return "", errors.New("登録の返事に WireGuard のつなぎ先がありません")
	}
	if h, _, err := net.SplitHostPort(addr); err == nil {
		addr = h
	}
	port := 2408
	if len(ports) > 0 {
		port = ports[0]
	}
	return net.JoinHostPort(addr, strconv.Itoa(port)), nil
}
