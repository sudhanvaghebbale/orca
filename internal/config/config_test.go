package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenWithoutFileUsesDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Get() != Defaults() {
		t.Errorf("got %+v, want defaults", st.Get())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("opening wrote a file before anything was changed")
	}
	if !Defaults().LANOnly {
		t.Error("a new install must only answer the home network")
	}
}

func TestSetPersistsAndReloads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	st, _ := Open(path)
	want := Defaults()
	want.ThumbSize = 640
	want.KeepOriginals = true
	want.LANOnly = false
	if err := st.Set(want); err != nil {
		t.Fatal(err)
	}
	if st.Get() != want {
		t.Errorf("current = %+v", st.Get())
	}
	again, err := Open(path)
	if err != nil || again.Get() != want {
		t.Fatalf("reloaded = %+v, %v", again.Get(), err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode().Perm())
	}
}

func TestSetRejectsOutOfRange(t *testing.T) {
	st := Memory(Defaults())
	for name, s := range map[string]Settings{
		"session": {SessionDays: 0, ThumbSize: 800, MaxUploadMB: 300},
		"thumb":   {SessionDays: 1, ThumbSize: 50, MaxUploadMB: 300},
		"upload":  {SessionDays: 1, ThumbSize: 800, MaxUploadMB: 0},
	} {
		if err := st.Set(s); err == nil {
			t.Errorf("%s: accepted %+v", name, s)
		}
	}
	if st.Get() != Defaults() {
		t.Error("a rejected change was applied")
	}
}

func TestOpenKeepsDefaultsForMissingFieldsAndRejectsDamage(t *testing.T) {
	dir := t.TempDir()
	partial := filepath.Join(dir, "partial.json")
	os.WriteFile(partial, []byte(`{"thumb_size": 400}`), 0o600)
	st, err := Open(partial)
	if err != nil || st.Get().ThumbSize != 400 || st.Get().SessionDays != Defaults().SessionDays || !st.Get().LANOnly {
		t.Errorf("partial: %+v, %v", st.Get(), err)
	}

	broken := filepath.Join(dir, "broken.json")
	os.WriteFile(broken, []byte(`{nope`), 0o600)
	if _, err := Open(broken); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("broken: %v", err)
	}
	bad := filepath.Join(dir, "bad.json")
	os.WriteFile(bad, []byte(`{"thumb_size": 1}`), 0o600)
	if _, err := Open(bad); err == nil {
		t.Error("out-of-range file accepted")
	}
}
