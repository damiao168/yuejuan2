package workerruntime

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// CanonicalResultJSON 返回用于计算结果 payload 哈希的确定性 JSON 封装；encoding/json 会排序 map 键，
// 因而语义相同的结果 map 会生成相同字节。
func CanonicalResultJSON(schema string, result map[string]any) ([]byte, error) {
	_, envelope, err := encodeResultJSON(schema, result)
	return envelope, err
}

// ResultPayloadHash 返回用于幂等完成检查和可信导入的规范 SHA-256 哈希。
func ResultPayloadHash(schema string, result map[string]any) (string, error) {
	_, hash, err := encodeTaskResult(schema, result)
	return hash, err
}

func encodeTaskResult(schema string, result map[string]any) ([]byte, string, error) {
	payload, envelope, err := encodeResultJSON(schema, result)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(envelope)
	return payload, hex.EncodeToString(sum[:]), nil
}

func encodeResultJSON(schema string, result map[string]any) ([]byte, []byte, error) {
	// 落库和回执散列使用同一次编码的结果，避免自定义 JSON 编码器返回两份不同内容。
	payload, err := json.Marshal(result)
	if err != nil {
		return nil, nil, err
	}
	envelope, err := json.Marshal(struct {
		Schema  string          `json:"schema"`
		Payload json.RawMessage `json:"payload"`
	}{
		Schema:  schema,
		Payload: payload,
	})
	return payload, envelope, err
}

func decodeTaskObject(raw []byte) (map[string]any, error) {
	var object map[string]any
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, err
	}
	if object == nil {
		object = map[string]any{}
	}
	return object, nil
}
