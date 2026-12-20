package capture

import (
	"bytes"
	"crypto/sha256"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/files"

	"github.com/jackc/pgx/v5/pgconn"
)

const fixturePrintLayout = `{"pages":[{"page_no":1,"width":420,"height":594}]}`

func studentPrintContextQueries() []printLedgerQuery {
	issued := time.Date(2026, 11, 16, 8, 0, 0, 0, time.FixedZone("test-offset", 8*3600))
	confirmed := &StudentPrintLayout{SourceSHA256: "source-hash", Pages: []StudentPrintQRPage{{PageNo: 1, X: .03, Y: .70, Width: .24, Height: .27}}}
	return []printLedgerQuery{
		{fragments: []string{"p.tenant_id=t.tenant_id", "p.exam_id=t.exam_id", "f.lifecycle_status='active'", "t.tenant_id=$1 AND t.id=$2::uuid AND t.status='locked'"},
			args: []driver.Value{"tenant", "template"}, columns: 6,
			values: [][]driver.Value{{"exam", "frozen-hash", []byte(fixturePrintLayout), "asset", "application/pdf", "source-hash"}}},
		{fragments: []string{"FROM exam_candidate_snapshot", "sh.template_content_hash=$3", "sh.status IN ('issued','observed','conflict')", "candidate.tenant_id=$1 AND candidate.exam_id=$4::uuid"},
			args: []driver.Value{"tenant", "template", "frozen-hash", "exam"}, columns: 9,
			values: [][]driver.Value{{"student-a", "01", "甲", "class", "一班", "expected", "sheet-a", "observed", "old-batch"},
				{"student-b", "02", "乙", "class", "一班", "expected", nil, nil, nil}}},
		{fragments: []string{"sh.tenant_id=b.tenant_id AND sh.print_batch_id=b.id", "bool_and(sh.status='issued')", "b.tenant_id=$1 AND b.template_id=$2::uuid", "ORDER BY b.issued_at DESC,b.id DESC"},
			args: []driver.Value{"tenant", "template"}, columns: 12,
			values: [][]driver.Value{{"new-batch", "issue", "", int64(2), int64(1), int64(2), int64(0), int64(0), int64(0), true, issued, nil},
				{"old-batch", "issue", "", int64(1), int64(1), int64(0), int64(1), int64(0), int64(0), false, issued.Add(-time.Hour), printLayoutJSON(confirmed)}}},
	}
}

func TestStudentPrintContextPreservesRosterAndPerBatchLayout(t *testing.T) {
	store := printLedgerStore(t, studentPrintContextQueries())
	mux := http.NewServeMux()
	mux.HandleFunc("GET /templates/{id}/print-context", NewHandler(store, nil, nil, nil, nil).GetStudentPrintContext)
	type response struct {
		Context StudentPrintContext `json:"print_context"`
	}
	out := captureWorkflowJSON[response](t, captureWorkflowRequest(t, mux, "GET", "/templates/template/print-context", "", nil, nil), http.StatusOK).Context
	if out.TemplateID != "template" || out.ExamID != "exam" || out.TemplateContentHash != "frozen-hash" ||
		out.PrintSource != (StudentPrintSource{FileAssetID: "asset", ContentType: "application/pdf", SHA256: "source-hash"}) ||
		!out.QRLayoutRequired || !reflect.DeepEqual(out.QRLayoutPageNos, []int{1}) {
		t.Fatalf("wrong frozen print context: %+v", out)
	}
	if len(out.Candidates) != 2 || !out.Candidates[0].HasActiveSheet || out.Candidates[0].ActivePrintBatchID != "old-batch" ||
		out.Candidates[0].ActiveSheetStatus != "observed" || out.Candidates[0].ActiveSheetSerial != "sheet-a" ||
		out.Candidates[1].StudentID != "student-b" || out.Candidates[1].HasActiveSheet || out.Candidates[1].ActiveSheetSerial != "" ||
		out.Candidates[1].AttendanceStatus != "expected" {
		t.Fatalf("roster lost a student without an active sheet or changed the existing sheet: %+v", out.Candidates)
	}
	if len(out.Batches) != 2 || out.Batches[0].PrintBatchID != "new-batch" || !out.Batches[0].Downloadable || !out.Batches[0].QRLayoutRequired ||
		out.Batches[0].QRLayout != nil || out.Batches[1].PrintBatchID != "old-batch" || out.Batches[1].Downloadable || out.Batches[1].QRLayoutRequired ||
		out.Batches[1].QRLayout == nil || out.Batches[1].ObservedCount != 1 || !strings.HasSuffix(out.Batches[1].IssuedAt.Format(time.RFC3339), "Z") {
		t.Fatalf("batch history lost its own confirmed layout or download status: %+v", out.Batches)
	}
}

func TestStudentPrintContextRejectsPartialLedger(t *testing.T) {
	readFailure := errors.New("synthetic print ledger stream interrupted")
	candidates := studentPrintContextQueries()[:2]
	candidates[1].readErr = readFailure
	batches := studentPrintContextQueries()
	batches[2].readErr = readFailure
	invalidLayout := studentPrintContextQueries()
	invalidLayout[2].values[1][11] = []byte(`{"pages":true}`)
	for _, tc := range []struct {
		name    string
		queries []printLedgerQuery
		want    error
	}{
		{name: "candidate rows", queries: candidates, want: readFailure},
		{name: "batch rows", queries: batches, want: readFailure},
		{name: "invalid stored layout", queries: invalidLayout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := printLedgerStore(t, tc.queries).GetStudentPrintContext(t.Context(), "tenant", "template")
			if err == nil || tc.want != nil && !errors.Is(err, tc.want) || out.TemplateID != "" || out.Candidates != nil || out.Batches != nil {
				t.Fatalf("ledger error returned partial context: %+v, %v", out, err)
			}
		})
	}
}

func TestConfirmStudentPrintLayoutKeepsFirstLayoutAndRejectsScannedSheets(t *testing.T) {
	background := samplePrintBackground(t)
	sum := sha256.Sum256(background.payload)
	hash := hex.EncodeToString(sum[:])
	input := StudentPrintLayout{SourceSHA256: hash, Pages: []StudentPrintQRPage{{PageNo: 1, X: .03, Y: .70, Width: .24, Height: .27}}}
	other := StudentPrintLayout{SourceSHA256: hash, Pages: []StudentPrintQRPage{{PageNo: 1, X: .05, Y: .70, Width: .24, Height: .27}}}
	args := []driver.Value{"tenant", "batch"}
	lockConflict := &pgconn.PgError{Code: "55P03", Message: "sheet already locked by scanning"}
	writeFailure := errors.New("synthetic print layout write failure")
	for _, tc := range []struct {
		name     string
		previous *StudentPrintLayout
		status   string
		lockErr  error
		writeErr error
		want     error
	}{
		{name: "first confirmation"},
		{name: "same layout replay", previous: &input},
		{name: "changed layout", previous: &other, want: ErrConflict},
		{name: "already scanned", status: "observed", want: ErrInvalidTransition},
		{name: "concurrent scan", lockErr: lockConflict, want: ErrConflict},
		{name: "write fails", writeErr: writeFailure, want: writeFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status := tc.status
			if status == "" {
				status = "issued"
			}
			// 扫描与确认可能同时锁定纸张。纸张锁冲突时立即回滚，此时还没读取底图或改动批次。
			lockSheets := captureTxQuery(1, [][]driver.Value{{"issued"}, {status}}, args, "FROM answer_sheet_print_sheet WHERE tenant_id=$1 AND print_batch_id=$2::uuid", "FOR UPDATE NOWAIT")
			lockSheets.queryErr = tc.lockErr
			steps := []collectionSQLStep{{kind: "begin"},
				captureTxQuery(6, [][]driver.Value{{"template", "frozen-hash", []byte(fixturePrintLayout), int64(2), int64(1), printLayoutJSON(tc.previous)}},
					args, "t.content_hash=b.template_content_hash", "b.tenant_id=$1 AND b.id=$2::uuid", "FOR UPDATE OF b NOWAIT"), lockSheets}
			if tc.lockErr == nil && status == "issued" {
				steps = append(steps, captureTxQuery(6, [][]driver.Value{{"asset", "bucket", "source.pdf", "application/pdf", hash, int64(len(background.payload))}},
					[]driver.Value{"tenant", "template", "frozen-hash"}, "FROM answer_sheet_template t", "t.tenant_id=$1 AND t.id=$2::uuid AND t.content_hash=$3"))
				if tc.previous == nil {
					write := captureTxExec([]driver.Value{"tenant", "batch", printLayoutJSON(&input)}, "UPDATE answer_sheet_print_batch SET print_layout=", "AND print_layout IS NULL")
					write.queryErr = tc.writeErr
					steps = append(steps, write)
				}
			}
			if tc.want != nil {
				steps = append(steps, collectionSQLStep{kind: "rollback"})
			} else {
				steps = append(steps, collectionSQLStep{kind: "commit"})
			}
			store, _ := collectionProbeStore(t, steps)
			objects := files.NewMemoryObjectStorage()
			if err := objects.Put(t.Context(), "bucket", "source.pdf", bytes.NewReader(background.payload), int64(len(background.payload)), "application/pdf"); err != nil {
				t.Fatal(err)
			}
			store.printObjects = objects
			out, err := store.ConfirmStudentPrintLayout(t.Context(), "tenant", "batch", input)
			if !errors.Is(err, tc.want) || tc.want != nil && out.SourceSHA256 != "" || tc.want == nil && !reflect.DeepEqual(out, input) {
				t.Fatalf("layout confirmation returned %+v, %v, want error %v", out, err, tc.want)
			}
		})
	}
}
