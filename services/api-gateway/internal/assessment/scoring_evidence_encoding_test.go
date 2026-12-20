package assessment

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"math"
	"testing"
)

func TestCreateScoringEvidenceRejectsUnrepresentableDataBeforeWrite(t *testing.T) {
	const id = "2acf8339-626b-4860-911d-5649427e56b5"
	for _, tc := range []struct {
		name   string
		mutate func(*CreateScoringEvidenceInput)
	}{
		{"nonfinite coordinate", func(i *CreateScoringEvidenceInput) { i.BoundingBox = &BoundingBox{X: math.NaN(), Width: 1, Height: 1} }},
		{"infinite width", func(i *CreateScoringEvidenceInput) { i.BoundingBox = &BoundingBox{Width: math.Inf(1), Height: 1} }},
		{"nonfinite quality", func(i *CreateScoringEvidenceInput) { value := math.NaN(); i.Quality = &value }},
		{"payload encode failure", func(i *CreateScoringEvidenceInput) { i.Payload["value"] = make(chan string) }},
		{"payload cannot be read back", func(i *CreateScoringEvidenceInput) { i.Payload["value"] = json.Number("1e400") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := CreateScoringEvidenceInput{SubmissionID: id, QuestionID: id, ExamQuestionSnapshotID: id,
				SourceArtifactID: id, EvidenceType: EvidenceTextSpan, Payload: map[string]any{"text": "test evidence"}}
			tc.mutate(&input)
			// 数据库连接器记录写入尝试。内存快照允许该证据类型，保证拒绝来自数据校验。
			probe := &scoringEvidenceUnexpectedDB{}
			db := sql.OpenDB(probe)
			t.Cleanup(func() { db.Close() })
			memory := NewMemoryStore()
			memory.snapshots["allowed"] = ExamQuestionSnapshot{ID: id, TenantID: id, QuestionID: id, AllowedEvidenceTypes: []EvidenceType{EvidenceTextSpan}}
			for _, store := range []Store{NewPostgresStore(db), memory} {
				if evidence, err := store.CreateScoringEvidence(t.Context(), id, input); !errors.Is(err, ErrInvalidInput) || evidence.ID != "" {
					t.Errorf("%T: malformed evidence must be rejected, id=%q err=%v", store, evidence.ID, err)
				}
			}
			if probe.accessed || len(memory.evidence) != 0 {
				t.Fatal("malformed evidence reached persistence")
			}
		})
	}
}

type scoringEvidenceUnexpectedDB struct{ accessed bool }

func (db *scoringEvidenceUnexpectedDB) Connect(context.Context) (driver.Conn, error) {
	db.accessed = true
	return nil, errors.New("unexpected scoring evidence database access")
}

func (*scoringEvidenceUnexpectedDB) Driver() driver.Driver { return nil }
