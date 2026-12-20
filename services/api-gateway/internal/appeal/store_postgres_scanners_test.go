package appeal

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

type appealAttachmentRow []byte

func (row appealAttachmentRow) Scan(dest ...any) error {
	// 详情与列表查询的附件列位置相同；其余列与解码结果无关。
	switch target := dest[12].(type) {
	case sql.Scanner:
		return target.Scan([]byte(row))
	case *[]byte:
		*target = row
		return nil
	default:
		return fmt.Errorf("unexpected appeal attachment destination %T", target)
	}
}

func TestScanAppealAttachment(t *testing.T) {
	scanners := []struct {
		name string
		scan func(scanner) (Appeal, error)
	}{
		{"detail", scanAppeal},
		{"list", scanAppealSummary},
	}
	cases := []struct {
		name string
		raw  appealAttachmentRow
		want map[string]any
	}{
		{name: "absent"},
		{name: "json null", raw: appealAttachmentRow("null")},
		{name: "empty object", raw: appealAttachmentRow("{}"), want: map[string]any{}},
		{name: "object", raw: appealAttachmentRow(`{"file_id":"synthetic-file"}`), want: map[string]any{"file_id": "synthetic-file"}},
	}
	for _, reader := range scanners {
		t.Run(reader.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					item, err := reader.scan(tc.raw)
					if err != nil || !reflect.DeepEqual(item.Attachment, tc.want) {
						t.Fatalf("attachment = %#v, err = %v; want %#v", item.Attachment, err, tc.want)
					}
				})
			}
			t.Run("array", func(t *testing.T) {
				item, err := reader.scan(appealAttachmentRow(`["not an object"]`))
				var typeErr *json.UnmarshalTypeError
				if !errors.As(err, &typeErr) || item.Attachment != nil {
					t.Fatalf("attachment = %#v, err = %v; want a JSON type error", item.Attachment, err)
				}
			})
		})
	}
}
