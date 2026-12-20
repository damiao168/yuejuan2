package org

import (
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

type schoolProjectionRow func(...any) error

func (row schoolProjectionRow) Scan(dest ...any) error {
	return row(dest...)
}

func TestScanSchoolProjectionDecodesEducationStages(t *testing.T) {
	for _, test := range []struct {
		name     string
		value    string
		want     []string
		wantType bool
	}{
		{name: "ordered stages", value: `["primary","middle"]`, want: []string{"primary", "middle"}},
		{name: "empty array", value: "[]", want: []string{}},
		{name: "historical JSON null", value: "null"},
		{name: "unexpected object", value: `{"stage":"primary"}`, wantType: true},
		{name: "mixed array cannot yield partial stages", value: `["primary",7,"middle"]`, wantType: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			row := schoolProjectionRow(func(dest ...any) error {
				*dest[0].(*string) = "school"
				*dest[1].(*string) = "tenant"
				*dest[2].(*string) = "Example School"
				*dest[3].(*string) = "example"
				*dest[4].(*[]byte) = []byte(test.value)
				*dest[5].(*string) = "active"
				*dest[6].(*int) = 9
				*dest[7].(*sql.NullInt32) = sql.NullInt32{Int32: 2024, Valid: true}
				*dest[8].(*time.Time) = time.Date(2026, time.December, 2, 0, 0, 0, 0, time.UTC)
				return nil
			})
			result, err := scanSchoolProjection(row)
			if test.wantType {
				var mismatch *json.UnmarshalTypeError
				if !errors.As(err, &mismatch) || !reflect.DeepEqual(result, School{}) {
					t.Fatalf("invalid stages returned a school or lost its error: %+v %v", result, err)
				}
				return
			}
			expected := School{ID: "school", TenantID: "tenant", Name: "Example School", Code: "example",
				Status: "active", EducationStages: test.want, CurrentAcademicYearStart: 2024}
			if err != nil || !reflect.DeepEqual(result, expected) {
				t.Fatalf("school or configured year changed: %+v %v", result, err)
			}
		})
	}
}

func TestScanSchoolProjectionPropagatesDatabaseReadError(t *testing.T) {
	readErr := errors.New("synthetic school projection read failed")
	row := schoolProjectionRow(func(...any) error { return readErr })
	result, err := scanSchoolProjection(row)
	if !errors.Is(err, readErr) || !reflect.DeepEqual(result, School{}) {
		t.Fatalf("database read error changed: %+v %v", result, err)
	}
}
