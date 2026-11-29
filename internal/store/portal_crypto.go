package store

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	pbkdf2Algo       = "pbkdf2-sha256"
	pbkdf2Iterations = 210000
	pbkdf2SaltLen    = 16
	pbkdf2KeyLen     = 32

	totpPeriodSec = 30
	totpDigits    = 6
	totpSkewSteps = 1 // 允许 ±30s 时钟漂移
)

// HashPassword 使用 Go 标准库 PBKDF2-HMAC-SHA256（210,000 次迭代 + 16 字节随机盐）生成密码哈希。
func HashPassword(password string) (string, error) {
	if len(password) < 8 {
		return "", fmt.Errorf("密码长度至少需要 8 位")
	}
	salt := make([]byte, pbkdf2SaltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return "", fmt.Errorf("生成密码盐失败: %w", err)
	}
	dk, err := pbkdf2.Key(sha256.New, password, salt, pbkdf2Iterations, pbkdf2KeyLen)
	if err != nil {
		return "", fmt.Errorf("派生密码哈希失败: %w", err)
	}
	return fmt.Sprintf("%s$%d$%s$%s",
		pbkdf2Algo,
		pbkdf2Iterations,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(dk),
	), nil
}

// VerifyPassword 恒定时间校验明文密码是否匹配存储哈希。
func VerifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != pbkdf2Algo {
		return false
	}
	iters, err := strconv.Atoi(parts[1])
	if err != nil || iters < 10000 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil || len(salt) == 0 {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || len(want) == 0 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iters, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

// DummyPasswordHash 用于账号不存在时的等时防枚举校验（固定合法格式，永远不匹配用户口令）。
var dummyPasswordHash = func() string {
	salt := make([]byte, pbkdf2SaltLen)
	dk, _ := pbkdf2.Key(sha256.New, "veyra-dummy-not-valid", salt, pbkdf2Iterations, pbkdf2KeyLen)
	return fmt.Sprintf("%s$%d$%s$%s",
		pbkdf2Algo,
		pbkdf2Iterations,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(dk),
	)
}()

// VerifyPasswordDummy 在账号缺失或未启用时消耗同等计算时间，防止通过响应耗时枚举团队名。
func VerifyPasswordDummy(password string) {
	_ = VerifyPassword(password, dummyPasswordHash)
}

// GeneratePortalPassword 生成易抄写的高熵初始密码（格式 xxxx-xxxx-xxxx-xxxx，去除易混淆字符 0/O/1/I/l）。
func GeneratePortalPassword() (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	raw := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return "", fmt.Errorf("生成随机密码失败: %w", err)
	}
	var b strings.Builder
	b.Grow(19)
	for i, v := range raw {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(alphabet[int(v)%len(alphabet)])
	}
	return b.String(), nil
}

// GenerateTOTPSecret 生成 20 字节（160 bit）随机密钥并编码为无填充大写 Base32（RFC 6238 / Google Authenticator 兼容）。
func GenerateTOTPSecret() (string, error) {
	raw := make([]byte, 20)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return "", fmt.Errorf("生成 TOTP 密钥失败: %w", err)
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw), nil
}

// BuildOTPAuthURI 生成标准 otpauth://totp/... URI，可直接编码为二维码供验证器 App 扫描。
func BuildOTPAuthURI(issuer, account, secret string) string {
	if issuer == "" {
		issuer = "Veyra"
	}
	label := url.PathEscape(issuer + ":" + account)
	q := url.Values{}
	q.Set("secret", strings.ToUpper(strings.TrimSpace(secret)))
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", strconv.Itoa(totpDigits))
	q.Set("period", strconv.Itoa(totpPeriodSec))
	return fmt.Sprintf("otpauth://totp/%s?%s", label, q.Encode())
}

// GenerateTOTPAt 计算指定时间步的 6 位 TOTP 动态码（RFC 6238 / RFC 4226 HMAC-SHA1）。
func GenerateTOTPAt(secret string, at time.Time) (string, int64, error) {
	step := at.Unix() / totpPeriodSec
	code, err := hotpSHA1(secret, uint64(step))
	if err != nil {
		return "", 0, err
	}
	return code, step, nil
}

// VerifyTOTP 校验 6 位动态码，允许 ±1 个时间步（±30s）时钟漂移。
// 命中时返回对应的 step，调用方需确保 step > last_totp_step 以防止同一验证码重放。
func VerifyTOTP(secret, code string, now time.Time) (int64, bool) {
	clean := strings.TrimSpace(strings.ReplaceAll(code, " ", ""))
	if len(clean) != totpDigits {
		return 0, false
	}
	for _, r := range clean {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	curStep := now.Unix() / totpPeriodSec
	for delta := int64(-totpSkewSteps); delta <= totpSkewSteps; delta++ {
		step := curStep + delta
		if step < 0 {
			continue
		}
		want, err := hotpSHA1(secret, uint64(step))
		if err != nil {
			return 0, false
		}
		if subtle.ConstantTimeCompare([]byte(clean), []byte(want)) == 1 {
			return step, true
		}
	}
	return 0, false
}

func hotpSHA1(secret string, counter uint64) (string, error) {
	norm := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(secret), " ", ""))
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(norm)
	if err != nil {
		// 兼容带 "=" 填充的密钥
		key, err = base32.StdEncoding.DecodeString(norm)
		if err != nil {
			return "", fmt.Errorf("无效 Base32 TOTP 密钥: %w", err)
		}
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	binCode := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])
	return fmt.Sprintf("%06d", binCode%1000000), nil
}

func generateSessionToken() (raw string, hashHex string, err error) {
	b := make([]byte, 32)
	if _, err = io.ReadFull(rand.Reader, b); err != nil {
		return "", "", fmt.Errorf("生成会话令牌失败: %w", err)
	}
	raw = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(raw))
	return raw, hex.EncodeToString(sum[:]), nil
}

func hashSessionToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
