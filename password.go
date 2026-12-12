package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"strconv"
	"strings"
)

// 口令存储：PBKDF2-HMAC-SHA256，标准库实现，保持零第三方依赖。
// 格式 pbkdf2-sha256$<迭代数>$<base64 盐>$<base64 摘要>
// 旧版本把口令明文写在 ini 里，verifyPassword 仍接受明文，
// 登录成功时由 upgradePassword 自动改写为哈希。
const (
	pwScheme = "pbkdf2-sha256"
	pwIter   = 120000
	pwSalt   = 16
	pwKey    = 32
)

func pbkdf2SHA256(pw, salt []byte, iter, keyLen int) []byte {
	prf := hmac.New(sha256.New, pw)
	prf.Write(salt)
	prf.Write([]byte{0, 0, 0, 1})
	u := prf.Sum(nil)
	out := make([]byte, 0, keyLen)
	out = append(out, u...)
	for i := 1; i < iter; i++ {
		prf.Reset()
		prf.Write(u)
		u = prf.Sum(u[:0])
		for j := range out {
			out[j] ^= u[j]
		}
	}
	return out[:keyLen]
}

func hashPassword(pw string) string {
	if pw == "" {
		return ""
	}
	salt := make([]byte, pwSalt)
	if _, err := rand.Read(salt); err != nil {
		return ""
	}
	sum := pbkdf2SHA256([]byte(pw), salt, pwIter, pwKey)
	return pwScheme + "$" + strconv.Itoa(pwIter) + "$" +
		base64.RawStdEncoding.EncodeToString(salt) + "$" +
		base64.RawStdEncoding.EncodeToString(sum)
}

func isHashed(stored string) bool {
	return strings.HasPrefix(stored, pwScheme+"$")
}

// verifyPassword 兼容三态：空口令（免密）、哈希、旧明文
func verifyPassword(stored, pw string) bool {
	if stored == "" {
		return pw == ""
	}
	if !isHashed(stored) {
		return safeEqual(stored, pw)
	}
	parts := strings.Split(stored, "$")
	if len(parts) != 4 {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 1000 || iter > 2000000 {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[2])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[3])
	if err1 != nil || err2 != nil {
		return false
	}
	got := pbkdf2SHA256([]byte(pw), salt, iter, len(want))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// passwordNeedsUpgrade 明文口令需要改写为哈希
func passwordNeedsUpgrade(stored string) bool {
	return stored != "" && !isHashed(stored)
}
