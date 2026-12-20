package services

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// Every new setting must participate in exactly one revision domain. Failing
// closed here also prevents no-op elision from losing writes to future fields.
func TestAllProfileFieldsHaveOneRevisionOwner(t *testing.T) {
	typ := reflect.TypeFor[AppSettings]()
	for i := 0; i < typ.NumField(); i++ {
		next := AppSettings{}
		field := reflect.ValueOf(&next).Elem().Field(i)
		switch field.Kind() {
		case reflect.String:
			field.SetString("x")
		case reflect.Bool:
			field.SetBool(true)
		case reflect.Int:
			field.SetInt(1)
		case reflect.Slice:
			field.Set(reflect.MakeSlice(field.Type(), 1, 1))
		case reflect.Map:
			field.Set(reflect.ValueOf(map[string]int{"x": 1}))
		case reflect.Struct:
			field.Field(0).SetString("changed")
		default:
			t.Fatal("missing test fixture for " + typ.Field(i).Name)
		}
		r := SettingsRevisions{}.advance(AppSettings{}, next)
		if r.Network+r.Scheduling+r.DNS+r.Routing+r.Preferences+r.Automation+r.Compatibility != 1 {
			t.Errorf("%s: %+v", typ.Field(i).Name, r)
		}
	}
}

func TestRevisionsPublishAtomicallyAndRejectStalePlans(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	s := NewSettingsService()
	prev, base := s.Read()
	if _, err := s.UpdateFields(AppSettings{Language: "en"}, []string{"language"}); err != nil {
		t.Fatal(err)
	}
	r := s.Revisions()
	if !r.SamePlan(base, "tun") || r.Preferences != 1 {
		t.Fatal(r)
	}
	if err := s.commitStart(base, "proxy"); err != nil {
		t.Fatal(err)
	}
	if s.Cached().Language != "en" || s.Cached().Mode != "proxy" {
		t.Fatal("lost concurrent update")
	}
	before := s.Revisions()
	if _, err := s.UpdateFields(AppSettings{DefaultOutbound: "direct"}, []string{"default_outbound"}); err != nil {
		t.Fatal(err)
	}
	if !s.Revisions().SamePlan(before, "proxy") || s.Revisions().SamePlan(before, "tun") {
		t.Fatal("routing dependency mismatch")
	}
	if _, err := s.UpdateFields(prev, []string{"default_outbound"}); err != nil {
		t.Fatal(err)
	}
	if err := s.commitStart(before, "tun"); !errors.Is(err, errPlanChanged) {
		t.Fatal("missed ABA", err)
	}
	disk := NewSettingsService().Revisions()
	if disk != s.Revisions() || disk.Routing != 2 || disk.Network != 1 {
		t.Fatal(disk)
	}
	if _, err := s.UpdateFields(prev, []string{"default_outbound"}); err != nil || s.Revisions() != disk {
		t.Fatal("no-op advanced revisions", err)
	}
	s.path = filepath.Join(t.TempDir(), "directory")
	if err := os.Mkdir(s.path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.commitStart(disk, "tun"); err == nil || s.Revisions() != disk || s.Cached().Mode != "proxy" {
		t.Fatal("published failed disk commit", err)
	}
}
