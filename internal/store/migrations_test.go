package store

import (
	"fmt"
	"io/fs"
	"path"
	"strings"
	"testing"
	"time"
)

// Each migration holds one statement, as migrate needs, and they are
// numbered in the order they run, without gaps or repeats.
func TestMigrationsHoldOneStatementEach(t *testing.T) {
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("found no migrations")
	}
	for i, file := range files {
		name := path.Base(file)
		if want := fmt.Sprintf("%04d_", i+1); !strings.HasPrefix(name, want) {
			t.Errorf("%s: want a name starting %s", name, want)
		}
		b, err := migrations.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if s := statement(b); s == "" || strings.Contains(s, ";") {
			t.Errorf("%s: want one statement, ending in the file's only semicolon", name)
		}
	}
}

// Whatever the DSN says, dates and times come back as time.Time in UTC:
// the store's reads depend on it.
func TestMySQLConfigReadsTimesInUTC(t *testing.T) {
	for _, dsn := range []string{
		"eranos:secret@tcp(127.0.0.1:3306)/eranos",
		"eranos:secret@tcp(127.0.0.1:3306)/eranos?parseTime=false&loc=Local",
	} {
		cfg, err := mysqlConfig(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if !cfg.ParseTime || cfg.Loc != time.UTC {
			t.Errorf("%s: parseTime %v, loc %v; want true and UTC", dsn, cfg.ParseTime, cfg.Loc)
		}
	}
}
