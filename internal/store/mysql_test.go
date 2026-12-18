package store_test

import (
	"os"
	"testing"

	"github.com/Silentt9879/eranos/internal/store"
	"github.com/Silentt9879/eranos/internal/store/storetest"
)

// TestMySQL runs the store tests against MySQL 8.0 or later. It needs
// ERANOS_TEST_MYSQL_DSN set to a database kept for testing, since the tests
// leave their groups in it. In PowerShell, for example:
//
//	$env:ERANOS_TEST_MYSQL_DSN = "root:secret@tcp(127.0.0.1:3306)/eranos_test"
func TestMySQL(t *testing.T) {
	dsn := os.Getenv("ERANOS_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set ERANOS_TEST_MYSQL_DSN to run these against MySQL")
	}
	s, err := store.OpenMySQL(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })

	// Opening it again finds the tables up to date, and changes nothing.
	again, err := store.OpenMySQL(t.Context(), dsn)
	if err != nil {
		t.Fatalf("opening a second time: %v", err)
	}
	again.Close()

	storetest.Run(t, func(*testing.T) store.Store { return s })
}
