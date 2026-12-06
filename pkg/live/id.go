package live

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
)

const idAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// newID 生成带前缀的短 ID，例如 TR_8Kd2mQ1sXa
func newID(prefix string) string {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return prefix + "_" + strings.Repeat("0", 12)
	}
	raw := base64.RawURLEncoding.EncodeToString(buf)
	out := make([]byte, 0, 12)
	for i := 0; i < len(raw) && len(out) < 12; i++ {
		c := raw[i]
		idx := strings.IndexByte(idAlphabet, c)
		if idx < 0 {
			continue
		}
		out = append(out, idAlphabet[idx%len(idAlphabet)])
	}
	for len(out) < 12 {
		out = append(out, 'A')
	}
	return prefix + "_" + string(out)
}
