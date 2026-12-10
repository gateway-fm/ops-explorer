package db

import (
	"io/fs"
	"strings"
	"testing"
)

func TestSSOOwnerMigrationSeparateFromLegacyStartup(t *testing.T) {
	legacy, e := fs.Sub(migrations, "migrations")
	if e != nil {
		t.Fatal(e)
	}
	files, e := fs.Glob(legacy, "*.sql")
	if e != nil || len(files) == 0 {
		t.Fatal("missing legacy migration")
	}
	for _, file := range files {
		raw, e := fs.ReadFile(legacy, file)
		if e != nil {
			t.Fatal(e)
		}
		if strings.Contains(string(raw), "explorer_sso_v2") || strings.Contains(string(raw), "explorer_sso_app") {
			t.Fatal("legacy automatic migrations depend on operational SSO roles/schema")
		}
	}
	owner, e := SSOMigrationFiles()
	if e != nil {
		t.Fatal(e)
	}
	files, e = fs.Glob(owner, "*.sql")
	if e != nil || len(files) != 2 {
		t.Fatal("offline SSO migration set", e)
	}
	for i, file := range files {
		raw, e := fs.ReadFile(owner, file)
		if e != nil || strings.Contains(string(raw), "CREATE ROLE") || i == 0 && !strings.Contains(string(raw), "CREATE SCHEMA explorer_sso_v2") {
			t.Fatal("SSO migration must use the externally provisioned fixed role", file, e)
		}
	}
}
