package config

import (
	"fmt"
	"regexp"
	"strings"
)

const LegacyModelCredentialKeyID = "legacy-v1"

var modelCredentialKeyIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// LoadModelCredentialKeyRing 供独立运维命令读取与网关相同的密钥来源，不依赖其他服务配置。
func LoadModelCredentialKeyRing() (activeID string, keys map[string]string, err error) {
	master, err := getEnvOrFile("EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY", "")
	if err != nil {
		return "", nil, err
	}
	ring, err := getEnvOrFile("EDUGRADE_MODEL_CREDENTIAL_KEYS", "")
	if err != nil {
		return "", nil, err
	}
	return (ModelSecretConfig{MasterKey: master, CredentialKeys: ring}).CredentialKeyRing()
}

// CredentialKeyRing 使用列表首项写入。旧变量也能提供兼容读密钥，保留旧密钥中的分隔符原文。
func (cfg ModelSecretConfig) CredentialKeyRing() (activeID string, keys map[string]string, err error) {
	keys = make(map[string]string)
	secrets := make(map[string]bool)
	if cfg.MasterKey != "" || cfg.CredentialKeys == "" {
		if !validModelCredentialKey(cfg.MasterKey) {
			return "", nil, fmt.Errorf("EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY must be a unique secret with at least 32 characters")
		}
		keys[LegacyModelCredentialKeyID] = cfg.MasterKey
		secrets[cfg.MasterKey] = true
	}
	if cfg.CredentialKeys == "" {
		return LegacyModelCredentialKeyID, keys, nil
	}
	for index, entry := range strings.Split(cfg.CredentialKeys, ",") {
		id, secret, ok := strings.Cut(entry, ":")
		// 第一项可以引用旧变量中的原文，使含分隔符的旧密钥也能先保持写入，再切换为只读。
		if index == 0 && ok && id == LegacyModelCredentialKeyID && secret == "" && cfg.MasterKey != "" {
			activeID = id
			continue
		}
		// 报错只给出位置。分隔符填错时，所谓 ID 可能实际包含密钥。
		if !ok || !modelCredentialKeyIDPattern.MatchString(id) || !validModelCredentialKey(secret) {
			return "", nil, fmt.Errorf("EDUGRADE_MODEL_CREDENTIAL_KEYS entry %d must be a valid key id and unique secret with at least 32 characters", index+1)
		}
		if _, duplicateID := keys[id]; duplicateID || secrets[secret] {
			return "", nil, fmt.Errorf("EDUGRADE_MODEL_CREDENTIAL_KEYS entry %d repeats a key id or secret", index+1)
		}
		if index == 0 {
			activeID = id
		}
		keys[id] = secret
		secrets[secret] = true
	}
	return activeID, keys, nil
}

func validModelCredentialKey(value string) bool {
	// 本地也持久化真实凭据，因此所有环境都拒绝已公开的旧默认值和示例值。
	return len(strings.TrimSpace(value)) >= 32 && value != localModelCredentialMasterKey &&
		!strings.Contains(value, "change_me") && !strings.Contains(value, "replace_with")
}
