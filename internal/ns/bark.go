package ns

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	crand "crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

func (a *App) SendBark(ctx context.Context, title, body, link, level string) error {
	rawURL := strings.TrimSpace(a.Cfg.Bark.URL)
	if rawURL == "" {
		return nil
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	deviceKey := segs[len(segs)-1]
	prefix := strings.Join(segs[:len(segs)-1], "/")
	endpoint := fmt.Sprintf("%s://%s/push", u.Scheme, u.Host)
	if prefix != "" {
		endpoint = fmt.Sprintf("%s://%s/%s/push", u.Scheme, u.Host, prefix)
	}

	inner := map[string]any{
		"title": title,
		"body":  body,
		"group": a.Cfg.Bark.Group,
	}
	if link != "" {
		inner["url"] = link
	}
	if level != "" {
		inner["level"] = level
	}
	if a.Cfg.Bark.Icon != "" {
		inner["icon"] = a.Cfg.Bark.Icon
	}

	var payload map[string]any
	if ek := strings.TrimSpace(a.Cfg.Bark.EncryptKey); ek != "" {
		plain, _ := json.Marshal(inner)
		ivBuf := make([]byte, 6)
		_, _ = crand.Read(ivBuf)
		iv := hex.EncodeToString(ivBuf)
		ct, err := EncryptBarkGCM(plain, []byte(ek), []byte(iv))
		if err != nil {
			return err
		}
		payload = map[string]any{"device_key": deviceKey, "ciphertext": ct, "iv": iv}
	} else {
		inner["device_key"] = deviceKey
		payload = inner
	}

	b, _ := json.Marshal(payload)
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := a.bark.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if resp.StatusCode != 200 {
		return fmt.Errorf("bark HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rb)))
	}
	return nil
}

func EncryptBarkGCM(plain, key, iv []byte) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(gcm.Seal(nil, iv, plain, nil)), nil
}
