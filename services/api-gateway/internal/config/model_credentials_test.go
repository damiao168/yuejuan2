package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	credentialFixtureOld = "synthetic-legacy-model-credential-key-32-only"
	credentialFixtureNew = "synthetic-current-model-credential-key-32-only"
)

func TestModelCredentialKeyRingRejectsInvalidAndDuplicateEntries(t *testing.T) {
	for _, tc := range []struct{ name, master, keys string }{
		{"bad id", "", "V2:" + credentialFixtureNew},
		{"missing colon", "", credentialFixtureNew},
		{"trailing separator", "", "v2:" + credentialFixtureNew + ","},
		{"short reader key", "", "v2:" + credentialFixtureNew + ",v1:short"},
		{"duplicate id", "", "v2:" + credentialFixtureNew + ",v2:" + credentialFixtureOld},
		{"duplicate secret", "", "v2:" + credentialFixtureNew + ",v1:" + credentialFixtureNew},
		{"legacy id supplied twice", credentialFixtureOld, "v2:" + credentialFixtureNew + ",legacy-v1:" + credentialFixtureOld},
		{"placeholder reader", "", "v2:" + credentialFixtureNew + ",v1:" + localModelCredentialMasterKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY", tc.master)
			t.Setenv("EDUGRADE_MODEL_CREDENTIAL_KEYS", tc.keys)
			t.Setenv("EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY_FILE", "")
			t.Setenv("EDUGRADE_MODEL_CREDENTIAL_KEYS_FILE", "")
			_, err := Load("")
			if err == nil || !strings.Contains(err.Error(), "EDUGRADE_MODEL_CREDENTIAL_KEYS") {
				t.Fatalf("expected key-ring configuration error, got %v", err)
			}
			if strings.Contains(err.Error(), credentialFixtureNew) || strings.Contains(err.Error(), credentialFixtureOld) {
				t.Fatal("configuration error exposed a model credential key")
			}
		})
	}
}

func TestModelCredentialKeyRingLoadsFileAndKeepsLegacySecretBytes(t *testing.T) {
	file := filepath.Join(t.TempDir(), "model-keys")
	if err := os.WriteFile(file, []byte("v2:"+credentialFixtureNew+"\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	legacy := credentialFixtureOld + ",: "
	t.Setenv("EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY", legacy)
	t.Setenv("EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY_FILE", "")
	t.Setenv("EDUGRADE_MODEL_CREDENTIAL_KEYS", "")
	t.Setenv("EDUGRADE_MODEL_CREDENTIAL_KEYS_FILE", file)
	active, keys, err := LoadModelCredentialKeyRing()
	if err != nil || active != "v2" || len(keys) != 2 || keys[LegacyModelCredentialKeyID] != legacy || keys["v2"] != credentialFixtureNew {
		t.Fatalf("incorrect key ring active ID %q or key material: %v", active, err)
	}
	t.Setenv("EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY", legacy)
	if _, err = Load(""); err == nil || !strings.Contains(err.Error(), "independent of every model credential key") {
		t.Fatalf("key ring permits reuse of historical key for review evidence: %v", err)
	}
	t.Setenv("EDUGRADE_MODEL_CREDENTIAL_KEYS", "v2:"+credentialFixtureNew)
	if _, _, err = LoadModelCredentialKeyRing(); err == nil || !strings.Contains(err.Error(), "cannot both be set") {
		t.Fatalf("inline and file key ring accepted together: %v", err)
	}
}

func TestModelCredentialKeyRingCanKeepLegacyWriterWhileAddingReader(t *testing.T) {
	settings := ModelSecretConfig{MasterKey: credentialFixtureOld + ",:", CredentialKeys: "legacy-v1:,v2:" + credentialFixtureNew}
	active, keys, err := settings.CredentialKeyRing()
	if err != nil || active != LegacyModelCredentialKeyID || len(keys) != 2 || keys[active] != settings.MasterKey || keys["v2"] != credentialFixtureNew {
		t.Fatalf("staged rollout did not keep legacy writer and add new reader: %v", err)
	}
}
