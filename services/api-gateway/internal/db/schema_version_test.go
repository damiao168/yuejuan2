package db

import "testing"

func TestGatewaySchemaVersionValidatesInclusiveRange(t *testing.T) {
	const minimum, maximum = "000237", "000248"
	for _, actual := range []string{"", "000236", "000249", "00024/", "00024x", "00024"} {
		if err := validateSchemaVersion(actual, minimum, maximum); err == nil {
			t.Fatalf("accepted incompatible database version %q", actual)
		}
	}
	for _, actual := range []string{minimum, "000238", maximum} {
		if err := validateSchemaVersion(actual, minimum, maximum); err != nil {
			t.Fatal(err)
		}
	}
}
