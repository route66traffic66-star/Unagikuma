package config

import (
	"errors"
	"testing"
)

func TestInsertRecordRejectsDuplicate(t *testing.T) {
	f, diags := Parse("monitors.conf", []byte("$FILE revision=1\n"))
	if HasErrors(diags) {
		t.Fatalf("parse: %v", diags)
	}
	first := RecordSpec{Name: "api", Type: "HTTP", Target: "https://a.example/health"}
	if err := f.InsertRecord(first); err != nil {
		t.Fatalf("first insert: %v", err)
	}
	second := RecordSpec{Name: "api", Type: "HTTP", Target: "https://b.example/health"}
	err := f.InsertRecord(second)
	if !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("second insert err = %v, want ErrAlreadyExists", err)
	}
	_, rec := f.findRecord("api")
	if rec == nil || rec.Target != first.Target {
		t.Fatalf("existing record was overwritten: %+v", rec)
	}
}
