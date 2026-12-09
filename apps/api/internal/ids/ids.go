// Package ids makes random identifiers and secrets.
package ids

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
)

func random(n int) []byte {
	b := make([]byte, n)
	// crypto/rand.Read never returns an error on supported platforms.
	_, _ = rand.Read(b)
	return b
}

// UUID returns a version 4 UUID.
func UUID() string {
	b := random(16)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// Token returns 256 bits of randomness, URL safe.
func Token() string { return base64.RawURLEncoding.EncodeToString(random(32)) }
