//go:build !windows

package cfone

import (
	"context"
	"errors"
)

// Login は Windows のほかでは使えない
func Login(ctx context.Context, team, title, dataDir string) (string, error) {
	return "", errors.New("Cloudflare One のログインは Windows でだけ使えます")
}
