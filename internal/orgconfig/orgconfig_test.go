package orgconfig

import (
	"os"
	"path/filepath"
	"testing"
)

func validFile() File {
	return File{Version: Version, DefaultOrg: "work", Orgs: map[string]Org{"work": {URL: "https://jenkins.example.test/context/", Username: "alice", Token: Token{Type: "env", Value: "JENDRAL_TOKEN"}}}}
}
func TestSaveAtomicOwnerOnlyAndNormalizesOnUse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	f := validFile()
	if err := f.SaveTo(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
	loaded, _, err := LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Orgs["work"].Username != "alice" {
		t.Fatalf("loaded %#v", loaded)
	}
}
func TestRejectsUnsafeURL(t *testing.T) {
	f := validFile()
	bad := f.Orgs["work"]
	bad.URL = "https://alice:token@jenkins.example.test/?query"
	f.Orgs["work"] = bad
	if err := f.Validate(); err == nil {
		t.Fatal("unsafe URL accepted")
	}
}
