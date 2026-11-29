package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const encPrefix = "enc:v1:"

var (
	// ErrCryptoKeyRequired 表示数据库中存在 enc:v1: 密文，但未配置 VEYRA_CRYPTO_KEY。
	ErrCryptoKeyRequired = errors.New("未配置 VEYRA_CRYPTO_KEY，无法加解密上游 API Key")
	// ErrCryptoDecryptFailed 表示密文格式损坏或 VEYRA_CRYPTO_KEY 不匹配。
	ErrCryptoDecryptFailed = errors.New("上游 API Key 解密失败")
)

type keyCipher struct {
	gcm cipher.AEAD
}

func newKeyCipher(secret string) (*keyCipher, error) {
	if secret == "" {
		return nil, nil
	}
	// 由任意长度口令经 SHA-256 派生 32 字节 AES-256 密钥。
	sum := sha256.Sum256([]byte(secret))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return nil, fmt.Errorf("初始化 AES-256: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("初始化 AES-GCM: %w", err)
	}
	return &keyCipher{gcm: gcm}, nil
}

// IsEncryptedSecret 判断存储值是否已使用 enc:v1: 静态加密格式。
func IsEncryptedSecret(v string) bool {
	return strings.HasPrefix(v, encPrefix)
}

// SetCryptoKey 配置可选的上游 API Key 静态落盘加密口令。
// 传入空字符串时保持 100% 明文兼容模式。
func (s *Store) SetCryptoKey(secret string) error {
	c, err := newKeyCipher(strings.TrimSpace(secret))
	if err != nil {
		return err
	}
	s.cipher = c
	return nil
}

func (s *Store) encryptSecret(plain string) (string, error) {
	if s.cipher == nil || plain == "" {
		return plain, nil
	}
	nonce := make([]byte, s.cipher.gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("生成加密 nonce: %w", err)
	}
	sealed := s.cipher.gcm.Seal(nonce, nonce, []byte(plain), nil)
	return encPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

func (s *Store) decryptSecret(stored string) (string, error) {
	if !IsEncryptedSecret(stored) {
		return stored, nil
	}
	if s.cipher == nil {
		return "", ErrCryptoKeyRequired
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, encPrefix))
	if err != nil || len(raw) < s.cipher.gcm.NonceSize() {
		return "", fmt.Errorf("%w: 密文格式无效", ErrCryptoDecryptFailed)
	}
	ns := s.cipher.gcm.NonceSize()
	plain, err := s.cipher.gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", fmt.Errorf("%w: 密钥不匹配或密文损坏", ErrCryptoDecryptFailed)
	}
	return string(plain), nil
}

// MigrateProviderKeys 扫描 providers 表，将未带 enc:v1: 前缀的存量明文 api_key
// 原地加密写回。幂等可重跑：已加密行会校验可解密后跳过。
func (s *Store) MigrateProviderKeys(ctx context.Context) (migrated int, skipped int, err error) {
	if s.cipher == nil {
		return 0, 0, ErrCryptoKeyRequired
	}
	type row struct {
		id     int64
		name   string
		apiKey string
	}
	err = s.WithinTx(ctx, func(tx *Store) error {
		rows, qerr := tx.q.QueryContext(ctx, `SELECT id, name, api_key FROM providers ORDER BY id`)
		if qerr != nil {
			return fmt.Errorf("扫描 providers: %w", qerr)
		}
		var items []row
		for rows.Next() {
			var r row
			if serr := rows.Scan(&r.id, &r.name, &r.apiKey); serr != nil {
				rows.Close()
				return serr
			}
			items = append(items, r)
		}
		if rerr := rows.Err(); rerr != nil {
			rows.Close()
			return rerr
		}
		rows.Close()

		now := time.Now().UnixMilli()
		for _, item := range items {
			if IsEncryptedSecret(item.apiKey) {
				if _, derr := tx.decryptSecret(item.apiKey); derr != nil {
					return fmt.Errorf("校验已加密 provider %s: %w", item.name, derr)
				}
				skipped++
				continue
			}
			enc, eerr := tx.encryptSecret(item.apiKey)
			if eerr != nil {
				return fmt.Errorf("加密 provider %s: %w", item.name, eerr)
			}
			if _, uerr := tx.q.ExecContext(ctx,
				`UPDATE providers SET api_key = ?, updated_at = ? WHERE id = ?`,
				enc, now, item.id); uerr != nil {
				return fmt.Errorf("写回 provider %s 密文: %w", item.name, uerr)
			}
			migrated++
		}
		return nil
	})
	return migrated, skipped, err
}
