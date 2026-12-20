package modelgovernance

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/config"
)

// CredentialCipher 在进程内固定写入密钥，并按存储的 ID 选择读取密钥。
type CredentialCipher struct {
	activeID string
	keys     map[string]cipher.AEAD
}

// NewCredentialCipher 使用旧版单密钥配置，保留原来的密文格式。
func NewCredentialCipher(masterKey string) (*CredentialCipher, error) {
	legacy := config.LegacyModelCredentialKeyID
	return NewCredentialKeyRing(legacy, map[string]string{legacy: masterKey})
}

// NewConfiguredCredentialCipher 使用网关和 Worker 共用的密钥设置。
func NewConfiguredCredentialCipher(cfg config.ModelSecretConfig) (*CredentialCipher, error) {
	activeID, keys, err := cfg.CredentialKeyRing()
	if err != nil {
		return nil, err
	}
	return NewCredentialKeyRing(activeID, keys)
}

// NewCredentialKeyRing 从已校验的配置装配密钥。调用方此后可以丢弃原始配置映射。
func NewCredentialKeyRing(activeID string, keys map[string]string) (*CredentialCipher, error) {
	if activeID == "" || keys[activeID] == "" {
		return nil, ErrManagedConfigUnavailable
	}
	ring := &CredentialCipher{activeID: activeID, keys: make(map[string]cipher.AEAD, len(keys))}
	for id, raw := range keys {
		if len(strings.TrimSpace(raw)) < 32 {
			return nil, ErrManagedConfigUnavailable
		}
		key := sha256.Sum256([]byte(raw))
		block, err := aes.NewCipher(key[:])
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		ring.keys[id] = aead
	}
	return ring, nil
}

// Encrypt 使用当前写入密钥，调用方须把密文、nonce 和写入密钥 ID 一起保存。
func (c *CredentialCipher) Encrypt(plaintext, tenantID, configID string) ([]byte, []byte, error) {
	if c == nil || strings.TrimSpace(plaintext) == "" {
		return nil, nil, ErrInvalidManagedConfig
	}
	aead := c.keys[c.activeID]
	if aead == nil {
		return nil, nil, ErrManagedConfigUnavailable
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, nil, err
	}
	ciphertext := aead.Seal(nil, nonce, []byte(plaintext), managedCredentialAAD(c.activeID, tenantID, configID))
	return ciphertext, nonce, nil
}

// Decrypt 只使用记录指定的密钥。无匹配密钥和认证失败返回相同错误，避免泄露密文细节。
func (c *CredentialCipher) Decrypt(keyID string, ciphertext, nonce []byte, tenantID, configID string) (string, error) {
	if c == nil {
		return "", ErrManagedConfigUnavailable
	}
	aead := c.keys[keyID]
	if aead == nil || len(nonce) != aead.NonceSize() || len(ciphertext) < aead.Overhead() {
		return "", ErrManagedConfigUnavailable
	}
	plaintext, err := aead.Open(nil, nonce, ciphertext, managedCredentialAAD(keyID, tenantID, configID))
	if err != nil {
		return "", ErrManagedConfigUnavailable
	}
	return string(plaintext), nil
}

func managedCredentialAAD(keyID, tenantID, configID string) []byte {
	// 此 ID 专用于旧密文和升级期间的兼容写入，不能改变旧版 AAD。
	if keyID == config.LegacyModelCredentialKeyID {
		return []byte("edugrade:model-api:v1:" + tenantID + ":" + configID)
	}
	return []byte("edugrade:model-api:v2:" + keyID + ":" + tenantID + ":" + configID)
}
