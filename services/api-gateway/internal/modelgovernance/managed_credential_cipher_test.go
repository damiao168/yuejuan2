package modelgovernance

import (
	"errors"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/config"
)

func TestModelCredentialCipherAuthenticatesStoredKeyID(t *testing.T) {
	ring, err := NewConfiguredCredentialCipher(config.ModelSecretConfig{
		CredentialKeys: "v2:synthetic-new-model-credential-key-32-chars",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 故意用同一个 AEAD 充当第二个 ID，单独验证 AAD 对 ID 的绑定，不让密钥差异掩盖缺陷。
	ring.keys["alias"] = ring.keys["v2"]
	ciphertext, nonce, err := ring.Encrypt("synthetic-model-api-key", "tenant-a", "config-a")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ring.Decrypt("v2", ciphertext, nonce, "tenant-a", "config-a"); err != nil || got != "synthetic-model-api-key" {
		t.Fatalf("decrypt using current key ID: %v", err)
	}
	for _, tc := range []struct{ id, tenant, model string }{
		{"alias", "tenant-a", "config-a"},
		{"missing", "tenant-a", "config-a"},
		{"v2", "tenant-b", "config-a"},
		{"v2", "tenant-a", "config-b"},
	} {
		if got, err := ring.Decrypt(tc.id, ciphertext, nonce, tc.tenant, tc.model); !errors.Is(err, ErrManagedConfigUnavailable) || got != "" {
			t.Fatalf("modified binding %+v was accepted: %v", tc, err)
		}
	}
}
