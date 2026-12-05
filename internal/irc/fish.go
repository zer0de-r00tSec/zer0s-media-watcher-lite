package irc

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"unicode/utf8"

	"media-watcher/internal/third_party/blowfish"
)

// FiSH (Blowfish) – wie mIRC-FiSH, ZNC crypt, irssi-fish.
// Verschlüsselte Nachrichten beginnen mit "+OK " oder "mcps ".
// ECB: FiSH-eigenes Base64. CBC: "+OK *" + Standard-Base64, Key mit "cbc:" davor.

const fishB64 = "./0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

// IsEncrypted: sieht nach FiSH aus.
func IsEncrypted(text string) bool {
	return strings.HasPrefix(text, "+OK ") || strings.HasPrefix(text, "mcps ")
}

// FishDecrypt entschlüsselt eine Nachricht. key darf mit "cbc:" (oder "ecb:") beginnen.
func FishDecrypt(key, text string) (string, error) {
	var payload string
	switch {
	case strings.HasPrefix(text, "+OK "):
		payload = text[4:]
	case strings.HasPrefix(text, "mcps "):
		payload = text[5:]
	default:
		return text, nil
	}
	cbc := false
	switch {
	case strings.HasPrefix(key, "cbc:"):
		cbc, key = true, key[4:]
	case strings.HasPrefix(key, "ecb:"):
		key = key[4:]
	}
	if strings.HasPrefix(payload, "*") {
		cbc, payload = true, payload[1:]
	}
	c, err := blowfish.NewCipher([]byte(key))
	if err != nil {
		return "", err
	}
	var out []byte
	if cbc {
		raw, err := base64.StdEncoding.DecodeString(payload)
		if err != nil || len(raw) < 16 || len(raw)%8 != 0 {
			return "", errors.New("FiSH-CBC: ungültige Daten")
		}
		prev := raw[:8]
		for i := 8; i < len(raw); i += 8 {
			blk := make([]byte, 8)
			c.Decrypt(blk, raw[i:i+8])
			for j := range blk {
				blk[j] ^= prev[j]
			}
			out = append(out, blk...)
			prev = raw[i : i+8]
		}
	} else {
		payload = strings.TrimSpace(payload)
		if len(payload) < 12 {
			return "", errors.New("FiSH: zu kurz")
		}
		for i := 0; i+12 <= len(payload); i += 12 {
			blk, err := fishDecodeBlock(payload[i : i+12])
			if err != nil {
				return "", err
			}
			c.Decrypt(blk, blk)
			out = append(out, blk...)
		}
	}
	out = bytes.TrimRight(out, "\x00")
	if !isMostlyText(out) {
		return "", errors.New("FiSH: falscher Schlüssel")
	}
	return string(out), nil
}

func fishDecodeBlock(s string) ([]byte, error) {
	var left, right uint32
	for i := 0; i < 6; i++ {
		v := strings.IndexByte(fishB64, s[i])
		if v < 0 {
			return nil, errors.New("FiSH: ungültiges Zeichen")
		}
		right |= uint32(v) << (uint(i) * 6)
	}
	for i := 0; i < 6; i++ {
		v := strings.IndexByte(fishB64, s[6+i])
		if v < 0 {
			return nil, errors.New("FiSH: ungültiges Zeichen")
		}
		left |= uint32(v) << (uint(i) * 6)
	}
	return []byte{byte(left >> 24), byte(left >> 16), byte(left >> 8), byte(left),
		byte(right >> 24), byte(right >> 16), byte(right >> 8), byte(right)}, nil
}

// FishEncryptECB (für Tests).
func FishEncryptECB(key, text string) string {
	c, _ := blowfish.NewCipher([]byte(key))
	b := []byte(text)
	for len(b)%8 != 0 {
		b = append(b, 0)
	}
	var sb strings.Builder
	sb.WriteString("+OK ")
	for i := 0; i < len(b); i += 8 {
		blk := make([]byte, 8)
		c.Encrypt(blk, b[i:i+8])
		left := uint32(blk[0])<<24 | uint32(blk[1])<<16 | uint32(blk[2])<<8 | uint32(blk[3])
		right := uint32(blk[4])<<24 | uint32(blk[5])<<16 | uint32(blk[6])<<8 | uint32(blk[7])
		for j := 0; j < 6; j++ {
			sb.WriteByte(fishB64[right&0x3f])
			right >>= 6
		}
		for j := 0; j < 6; j++ {
			sb.WriteByte(fishB64[left&0x3f])
			left >>= 6
		}
	}
	return sb.String()
}

// FishEncryptCBC (für Tests).
func FishEncryptCBC(key, text string, iv []byte) string {
	c, _ := blowfish.NewCipher([]byte(key))
	b := []byte(text)
	for len(b)%8 != 0 {
		b = append(b, 0)
	}
	out := append([]byte{}, iv...)
	prev := iv
	for i := 0; i < len(b); i += 8 {
		blk := make([]byte, 8)
		for j := 0; j < 8; j++ {
			blk[j] = b[i+j] ^ prev[j]
		}
		c.Encrypt(blk, blk)
		out = append(out, blk...)
		prev = blk
	}
	return "+OK *" + base64.StdEncoding.EncodeToString(out)
}

func isMostlyText(b []byte) bool {
	if len(b) == 0 || !utf8.Valid(b) {
		return false
	}
	bad := 0
	for _, c := range b {
		if c < 0x20 && c != '\x02' && c != '\x03' && c != '\x0f' && c != '\x16' && c != '\x1d' && c != '\x1f' && c != '\t' {
			bad++
		}
	}
	return bad*10 < len(b)
}
