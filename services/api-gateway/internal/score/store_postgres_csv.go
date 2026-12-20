package score

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/csvsafe"
)

func (s *PostgresStore) ExportGradesCSV(ctx context.Context, tenantID string, examID string, actorID string) (ExportResult, error) {
	grades, err := s.listGrades(ctx, tenantID, examID, false)
	if err != nil {
		return ExportResult{}, err
	}
	return exportGradesCSV(tenantID, examID, actorID, grades)
}

func exportGradesCSV(tenantID, examID, actorID string, grades []SubmissionGrade) (ExportResult, error) {
	if len(grades) == 0 {
		return ExportResult{}, ErrNotFound
	}
	var buf bytes.Buffer
	exportedAt := time.Now().UTC().Format(time.RFC3339)
	watermark := fmt.Sprintf("EduGrade export internal-draft tenant=%s exam=%s actor=%s at=%s", tenantID, examID, actorID, exportedAt)
	if err := writeInternalGradesCSV(&buf, grades, actorID, exportedAt, watermark); err != nil {
		return ExportResult{}, err
	}
	return ExportResult{
		Filename:    fmt.Sprintf("exam-%s-internal-grades.csv", examID),
		ContentType: "text/csv; charset=utf-8",
		Content:     buf.Bytes(),
		RowCount:    len(grades),
		Watermark:   watermark,
	}, nil
}

// writeInternalGradesCSV 保留旧客户端核对用的十列格式。完整编码后才由调用方返回附件。
func writeInternalGradesCSV(out io.Writer, grades []SubmissionGrade, actorID, exportedAt, watermark string) error {
	writer := csv.NewWriter(out)
	if err := writer.Write([]string{"submission_id", "student_id", "anonymous_code", "total_score", "max_score", "status", "locked", "exported_by", "exported_at", "watermark"}); err != nil {
		return err
	}
	for _, grade := range grades {
		if err := writer.Write(csvsafe.Row([]string{
			grade.SubmissionID,
			grade.StudentID,
			grade.AnonymousCode,
			fmt.Sprintf("%.2f", grade.TotalScore),
			fmt.Sprintf("%.2f", grade.MaxScore),
			grade.Status,
			fmt.Sprintf("%t", grade.Locked),
			actorID,
			exportedAt,
			watermark,
		})); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}
