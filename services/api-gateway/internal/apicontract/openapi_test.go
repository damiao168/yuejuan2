package apicontract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestWorkerFailureAliasesStayDeprecatedAndPayloadCompatible(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "openapi", "edugrade-api.openapi.json"))
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	paths := object(t, document, "paths")
	const mathRoute = "/api/v1/internal/math-verification/tasks/{taskId}"
	for _, route := range []string{
		"/api/v1/internal/worker/tasks/{taskId}",
		"/api/v1/internal/capture/files/{fileId}",
		"/api/v1/internal/page-registration-runs/{runId}",
		"/api/v1/internal/page-template-match-runs/{runId}",
		"/api/v1/ocr-tasks/{id}",
		mathRoute,
	} {
		t.Run(route, func(t *testing.T) {
			canonicalPath := route + "/failure"
			legacy := object(t, object(t, paths, route+"/fail"), "post")
			canonical := object(t, object(t, paths, canonicalPath), "post")
			if legacy["deprecated"] != true || canonical["deprecated"] == true {
				t.Fatal("only the compatibility path should be deprecated")
			}
			description, _ := legacy["description"].(string)
			if !strings.Contains(description, canonicalPath) {
				t.Fatal("deprecated operation must point to its replacement")
			}
			if legacy["operationId"] == canonical["operationId"] {
				t.Fatal("canonical and compatibility operations need distinct SDK method names")
			}
			if route == mathRoute && legacy["operationId"] != "failMathVerificationRuntimeTask" {
				t.Fatal("the existing math verification SDK method must remain available")
			}
			for _, field := range []string{"requestBody", "responses"} {
				if !reflect.DeepEqual(legacy[field], canonical[field]) {
					t.Errorf("canonical and compatibility paths must agree on %s", field)
				}
			}
		})
	}
}

func TestCorePilotOpenAPIContract(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "openapi", "edugrade-api.openapi.json"))
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatalf("OpenAPI contract must be valid JSON: %v", err)
	}
	if document["openapi"] != "3.1.0" || document["x-edugrade-coverage"] != "core-pilot-partial" {
		t.Fatalf("contract must declare OpenAPI 3.1 and honest partial coverage: %#v", document)
	}
	paths := object(t, document, "paths")
	operationIDs := map[string]bool{}
	for _, path := range []string{"/api/v1/exams", "/api/v1/exams/{examId}/submissions", "/api/v1/review-tasks", "/api/v1/appeals"} {
		operation := object(t, object(t, paths, path), "get")
		operationID, ok := operation["operationId"].(string)
		if !ok || operationID == "" || operationIDs[operationID] {
			t.Fatalf("operationId must be present and unique for %s", path)
		}
		operationIDs[operationID] = true
		parameters, ok := operation["parameters"].([]any)
		if !ok || !hasRef(parameters, "#/components/parameters/Limit") || !hasRef(parameters, "#/components/parameters/Cursor") {
			t.Fatalf("cursor list %s must use the common limit and cursor contract", path)
		}
		responses := object(t, operation, "responses")
		for _, status := range []string{"200", "400", "401", "403"} {
			if _, ok := responses[status]; !ok {
				t.Fatalf("%s is missing response %s", path, status)
			}
		}
	}
	if _, ok := paths["/api/v1/subjective-grading-batches/{batchId}/enqueue"]; !ok {
		t.Fatal("subjective batch partial enqueue semantics must remain contracted")
	}
}

func object(t *testing.T, value map[string]any, key string) map[string]any {
	t.Helper()
	object, ok := value[key].(map[string]any)
	if !ok {
		t.Fatalf("%s must be an object", key)
	}
	return object
}

func hasRef(values []any, expected string) bool {
	for _, value := range values {
		if object, ok := value.(map[string]any); ok && object["$ref"] == expected {
			return true
		}
	}
	return false
}
