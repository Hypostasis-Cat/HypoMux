package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestApprovedCommitsRecheckRevocationWithoutBlockingLocalEdits(t *testing.T) {
	s := Open(t.TempDir(), Autostart{})
	start := s.Cached()
	base := s.Revisions()
	for _, disabled := range []bool{true, false} {
		if _, err := s.UpdateFields(Settings{DisableExternalControl: disabled}, []string{"disable_external_control"}); err != nil {
			t.Fatal(err)
		}
		if err := s.CommitApprovedStart(base, start.Mode); !errors.Is(err, ErrPlanChanged) {
			t.Fatal("revoked startup committed", disabled, err)
		}
		if err := s.CommitApprovedStrategy(base, "weighted"); !errors.Is(err, ErrPlanChanged) {
			t.Fatal("revoked strategy committed", disabled, err)
		}
	}
	if s.Revisions().Scheduling != base.Scheduling || s.Revisions().Network != base.Network {
		t.Fatal("rejected external operation changed the plan")
	}
	if err := s.CommitStart(base, start.Mode); err != nil {
		t.Fatal("local startup blocked by automation edit", err)
	}
}

// Every new setting must participate in exactly one revision domain. Failing
// closed here also prevents no-op elision from losing writes to future fields.
func TestAllProfileFieldsHaveOneRevisionOwner(t *testing.T) {
	typ := reflect.TypeFor[Profile]()
	for _, property := range reflect.VisibleFields(typ) {
		if property.Anonymous {
			continue
		}
		next := Profile{}
		field := reflect.ValueOf(&next).Elem().FieldByIndex(property.Index)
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
			if field.Type() == reflect.TypeFor[LocalPolicy]() {
				field.Set(reflect.ValueOf(LocalPolicy{Apps: []LocalApp{{Process: "app.exe"}}}))
			} else {
				field.Field(0).SetString("changed")
			}
		default:
			t.Fatal("missing test fixture for " + property.Name)
		}
		r := Revisions{}.advance(Profile{}, next)
		if r.Network+r.Scheduling+r.DNS+r.Routing+r.Preferences+r.Updates+r.Automation+r.Compatibility != 1 {
			t.Errorf("%s: %+v", property.Name, r)
		}
	}
}

func TestRevisionsPublishAtomicallyAndRejectStalePlans(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	s := New()
	prev, base := s.Read()
	language := "en"
	if prev.Language == "en" {
		language = "zh"
	}
	if _, err := s.UpdateFields(Settings{Language: language}, []string{"language"}); err != nil {
		t.Fatal(err)
	}
	r := s.Revisions()
	if !r.SamePlan(base, "tun") || r.Preferences != 1 {
		t.Fatal(r)
	}
	if err := s.CommitStart(base, "proxy"); err != nil {
		t.Fatal(err)
	}
	if s.Cached().Language != language || s.Cached().Mode != "proxy" {
		t.Fatal("lost concurrent update")
	}
	before := s.Revisions()
	if _, err := s.UpdateFields(Settings{DefaultOutbound: "direct"}, []string{"default_outbound"}); err != nil {
		t.Fatal(err)
	}
	if !s.Revisions().SamePlan(before, "proxy") || s.Revisions().SamePlan(before, "tun") {
		t.Fatal("routing dependency mismatch")
	}
	if _, err := s.UpdateFields(prev.Settings, []string{"default_outbound"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitStart(before, "tun"); !errors.Is(err, ErrPlanChanged) {
		t.Fatal("missed ABA", err)
	}
	disk := New().Revisions()
	if disk != s.Revisions() || disk.Routing != 2 || disk.Network != 1 {
		t.Fatal(disk)
	}
	if _, err := s.UpdateFields(prev.Settings, []string{"default_outbound"}); err != nil || s.Revisions() != disk {
		t.Fatal("no-op advanced revisions", err)
	}
	s.path = filepath.Join(t.TempDir(), "directory")
	if err := os.Mkdir(s.path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitStart(disk, "tun"); err == nil || s.Revisions() != disk || s.Cached().Mode != "proxy" {
		t.Fatal("published failed disk commit", err)
	}
}
