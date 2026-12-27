// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package runner

import (
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestInitDB(t *testing.T) {
	db, err := InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB(:memory:) failed: %v", err)
	}
	defer func() { _ = db.Close() }()

	// Verify tables exist
	tables := []string{"selene", "selene_tests", "selene_kills"}
	for _, table := range tables {
		var name string
		err := db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&name)
		if err != nil {
			t.Fatalf("table %q not found in sqlite_master: %v", table, err)
		}
		if name != table {
			t.Errorf("expected table name %q, got %q", table, name)
		}
	}

	// Verify views exist
	views := []string{"selene_survived", "selene_excluded", "selene_zero_kill_tests", "selene_summary"}
	for _, view := range views {
		var name string
		err := db.QueryRow("SELECT name FROM sqlite_master WHERE type='view' AND name=?", view).Scan(&name)
		if err != nil {
			t.Fatalf("view %q not found in sqlite_master: %v", view, err)
		}
		if name != view {
			t.Errorf("expected view name %q, got %q", view, name)
		}
	}
}

func TestWriteResultsAndViews(t *testing.T) {
	db, err := InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer func() { _ = db.Close() }()

	mutations := []MutationRecord{
		{
			ID:       "mut-1",
			Mutator:  "boundary_incdec",
			File:     "foo.go",
			Line:     10,
			Col:      5,
			Status:   "killed",
			KilledBy: []string{"TestFoo", "TestBar"},
		},
		{
			ID:       "mut-2",
			Mutator:  "reverse_if_cond",
			File:     "foo.go",
			Line:     20,
			Col:      8,
			Status:   "survived",
			KilledBy: nil,
		},
		{
			ID:       "mut-3",
			Mutator:  "expression",
			File:     "bar.go",
			Line:     15,
			Col:      3,
			Status:   "uncovered",
			KilledBy: nil,
		},
		{
			ID:       "mut-4",
			Mutator:  "expression",
			File:     "bar.go",
			Line:     30,
			Col:      4,
			Status:   "timeout",
			KilledBy: nil,
		},
		{
			ID:       "mut-5",
			Mutator:  "literals",
			File:     "baz.go",
			Line:     5,
			Col:      1,
			Status:   "build_failure",
			KilledBy: nil,
		},
		{
			ID:       "mut-6",
			Mutator:  "string_literal",
			File:     "cleanup.go",
			Line:     12,
			Col:      15,
			Status:   "excluded",
			KilledBy: []string{"argument to os.RemoveAll"},
		},
	}

	tests := []TestRecord{
		{
			TestName:        "TestFoo",
			Package:         "example.com/pkg",
			Status:          "good",
			MutationsKilled: 1,
			KilledMutantIDs: []string{"mut-1"},
		},
		{
			TestName:        "TestUseless",
			Package:         "example.com/pkg",
			Status:          "bad",
			MutationsKilled: 0,
			KilledMutantIDs: nil,
		},
	}

	if err := WriteResults(db, mutations, tests); err != nil {
		t.Fatalf("WriteResults failed: %v", err)
	}

	// 1. Verify selene table
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM selene").Scan(&count); err != nil {
		t.Fatalf("count query failed: %v", err)
	}
	if count != 6 {
		t.Errorf("expected 6 mutations, got %d", count)
	}

	var killedBy string
	err = db.QueryRow("SELECT killed_by FROM selene WHERE id = 'mut-1'").Scan(&killedBy)
	if err != nil {
		t.Fatalf("failed to query mut-1: %v", err)
	}
	if killedBy != "TestFoo,TestBar" {
		t.Errorf("expected killed_by 'TestFoo,TestBar', got %q", killedBy)
	}

	// 2. Verify selene_survived view
	rows, err := db.Query("SELECT id, mutator, file, line, col FROM selene_survived")
	if err != nil {
		t.Fatalf("failed to query selene_survived: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var survivedIDs []string
	for rows.Next() {
		var id, mutatorName, file string
		var line, col int
		if err := rows.Scan(&id, &mutatorName, &file, &line, &col); err != nil {
			t.Fatalf("failed to scan selene_survived row: %v", err)
		}
		survivedIDs = append(survivedIDs, id)
		if id == "mut-2" {
			if mutatorName != "reverse_if_cond" || file != "foo.go" || line != 20 || col != 8 {
				t.Errorf("unexpected survived record fields: got %s, %s, %d, %d", mutatorName, file, line, col)
			}
		}
	}
	if !reflect.DeepEqual(survivedIDs, []string{"mut-2"}) {
		t.Errorf("expected survived IDs ['mut-2'], got %v", survivedIDs)
	}

	// 3. Verify selene_excluded view and QueryExcluded
	excludedRecords, err := QueryExcluded(db)
	if err != nil {
		t.Fatalf("QueryExcluded failed: %v", err)
	}
	if len(excludedRecords) != 1 || excludedRecords[0].ID != "mut-6" {
		t.Errorf("expected excluded record 'mut-6', got %+v", excludedRecords)
	}
	if len(excludedRecords[0].KilledBy) == 0 || excludedRecords[0].KilledBy[0] != "argument to os.RemoveAll" {
		t.Errorf("expected reason 'argument to os.RemoveAll', got %+v", excludedRecords[0].KilledBy)
	}

	// 4. Verify selene_zero_kill_tests view and QueryZeroKillTests
	zeroKillRecords, err := QueryZeroKillTests(db)
	if err != nil {
		t.Fatalf("QueryZeroKillTests failed: %v", err)
	}
	if len(zeroKillRecords) != 1 || zeroKillRecords[0].TestName != "TestUseless" {
		t.Errorf("expected zero kill test 'TestUseless', got %+v", zeroKillRecords)
	}

	// 5. Verify selene_summary view
	summary, err := QuerySummary(db)
	if err != nil {
		t.Fatalf("QuerySummary failed: %v", err)
	}
	if summary.TotalMutations != 6 {
		t.Errorf("expected total 6, got %d", summary.TotalMutations)
	}
	if summary.Killed != 1 {
		t.Errorf("expected killed 1, got %d", summary.Killed)
	}
	if summary.Survived != 1 {
		t.Errorf("expected survived 1, got %d", summary.Survived)
	}
	if summary.Uncovered != 1 {
		t.Errorf("expected uncovered 1, got %d", summary.Uncovered)
	}
	if summary.Timeouts != 1 {
		t.Errorf("expected timeouts 1, got %d", summary.Timeouts)
	}
	if summary.SafetyExcluded != 1 {
		t.Errorf("expected safety_excluded 1, got %d", summary.SafetyExcluded)
	}
}

func TestWriteResults_FailsFastOnDuplicateID(t *testing.T) {
	db, err := InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer func() { _ = db.Close() }()

	dupMuts := []MutationRecord{
		{ID: "m1", Mutator: "mut1", File: "a.go", Package: "example.com/pkg", FunctionName: "Foo", Line: 1, Col: 1, Status: "survived"},
		{ID: "m1", Mutator: "mut1", File: "a.go", Package: "example.com/pkg", FunctionName: "Foo", Line: 1, Col: 5, Status: "killed", KilledBy: []string{"TestA"}},
	}
	if err := WriteResults(db, dupMuts, nil); err == nil {
		t.Fatalf("expected WriteResults to fail fast on duplicate primary key m1, but it succeeded")
	}
}

func TestWriteResults_CompositePrimaryKeyAndKillsTable(t *testing.T) {
	db, err := InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer func() { _ = db.Close() }()

	mutations := []MutationRecord{
		{
			ID:           "pkg/fog/fog.go:Arithmetic_10:0",
			Mutator:      "ArithmeticMutator",
			File:         "pkg/fog/fog.go",
			Package:      "example.com/pkg/fog",
			FunctionName: "Score",
			Line:         10,
			Col:          12,
			Status:       "killed",
			KilledBy:     []string{"TestRegister/sub1"},
		},
	}

	// Same test_name "TestRegister" in multiple packages should not collide on (package, test_name) PK
	tests := []TestRecord{
		{
			TestName:        "TestRegister/sub1",
			Package:         "example.com/pkg/fog",
			Status:          "good",
			MutationsKilled: 1,
			KilledMutantIDs: []string{"pkg/fog/fog.go:Arithmetic_10:0"},
		},
		{
			TestName:        "TestRegister",
			Package:         "example.com/pkg/seo",
			Status:          "not_run",
			MutationsKilled: 0,
		},
		{
			TestName:        "TestRegister",
			Package:         "example.com/pkg/vale",
			Status:          "zero_kills",
			MutationsKilled: 0,
		},
	}

	if err := WriteResults(db, mutations, tests); err != nil {
		t.Fatalf("WriteResults failed: %v", err)
	}

	var testCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM selene_tests").Scan(&testCount); err != nil {
		t.Fatalf("count selene_tests failed: %v", err)
	}
	if testCount != 3 {
		t.Errorf("expected 3 rows in selene_tests across packages, got %d", testCount)
	}

	var killCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM selene_kills WHERE mutant_id = 'pkg/fog/fog.go:Arithmetic_10:0' AND package = 'example.com/pkg/fog' AND test_name = 'TestRegister/sub1'").Scan(&killCount); err != nil {
		t.Fatalf("query selene_kills failed: %v", err)
	}
	if killCount != 1 {
		t.Errorf("expected 1 row in selene_kills, got %d", killCount)
	}
}

func TestWriteResults_TransactionRollback(t *testing.T) {
	db, err := InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer func() { _ = db.Close() }()

	// Initial data
	mutations := []MutationRecord{
		{ID: "m1", Mutator: "mut1", File: "a.go", Line: 1, Col: 1, Status: "killed"},
	}
	if err := WriteResults(db, mutations, nil); err != nil {
		t.Fatalf("WriteResults failed: %v", err)
	}

	// Drop the table to simulate error during WriteResults
	if _, err := db.Exec("DROP TABLE selene_tests"); err != nil {
		t.Fatalf("failed to drop table: %v", err)
	}

	// Attempting to write tests will fail and roll back the whole transaction
	err = WriteResults(db, []MutationRecord{
		{ID: "m2", Mutator: "mut2", File: "b.go", Line: 2, Col: 2, Status: "survived"},
	}, []TestRecord{
		{TestName: "TestB", Package: "pkg", Status: "good", MutationsKilled: 1},
	})
	if err == nil {
		t.Fatalf("expected WriteResults to fail when table missing, but it succeeded")
	}

	// Verify m2 was rolled back and only m1 remains
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM selene").Scan(&count); err != nil {
		t.Fatalf("query count failed: %v", err)
	}
	if count != 1 {
		t.Errorf("expected count 1 after rollback, got %d", count)
	}

	var id string
	if err := db.QueryRow("SELECT id FROM selene").Scan(&id); err != nil {
		t.Fatalf("query id failed: %v", err)
	}
	if id != "m1" {
		t.Errorf("expected remaining ID 'm1', got %q", id)
	}
}

func TestSaveResultsToDB(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "selene_db_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer func() { _ = os.RemoveAll(tempDir) }()

	dbPath := filepath.Join(tempDir, "nested", "dir", "test_selene.db")

	mutations := []MutationRecord{
		{ID: "m1", Mutator: "mutator1", File: "file1.go", Line: 10, Col: 2, Status: "killed", KilledBy: []string{"Test1"}},
		{ID: "m2", Mutator: "mutator2", File: "file2.go", Line: 20, Col: 4, Status: "survived"},
	}
	tests := []TestRecord{
		{TestName: "Test1", Package: "main", Status: "good", MutationsKilled: 1, KilledMutantIDs: []string{"m1"}},
	}

	if err := SaveResultsToDB(dbPath, mutations, tests); err != nil {
		t.Fatalf("SaveResultsToDB failed: %v", err)
	}

	// Verify database file exists and contains the data
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("database file was not created: %v", err)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("failed to reopen saved db: %v", err)
	}
	defer func() { _ = db.Close() }()

	summary, err := QuerySummary(db)
	if err != nil {
		t.Fatalf("QuerySummary failed: %v", err)
	}
	if summary.TotalMutations != 2 || summary.Killed != 1 || summary.Survived != 1 {
		t.Errorf("unexpected summary: %+v", summary)
	}
}

func TestQuerySummary_Empty(t *testing.T) {
	db, err := InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer func() { _ = db.Close() }()

	summary, err := QuerySummary(db)
	if err != nil {
		t.Fatalf("QuerySummary on empty db failed: %v", err)
	}
	if summary.TotalMutations != 0 || summary.Killed != 0 || summary.Survived != 0 || summary.Uncovered != 0 || summary.Timeouts != 0 {
		t.Errorf("expected all zeros for empty db, got %+v", summary)
	}
}

func TestSaveResultsToDB_AtomicRollbackPreservesPriorRows(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "atomic.db")

	initialMuts := []MutationRecord{
		{ID: "orig-1", Mutator: "Arithmetic", File: "calc.go", Package: "example.com/calc", FunctionName: "Add", Line: 10, Col: 5, Status: "killed", KilledBy: []string{"TestAdd"}},
		{ID: "orig-2", Mutator: "Comparison", File: "calc.go", Package: "example.com/calc", FunctionName: "Add", Line: 12, Col: 8, Status: "survived"},
	}
	initialTests := []TestRecord{
		{TestName: "TestAdd", Package: "example.com/calc", Status: "good", MutationsKilled: 1, KilledMutantIDs: []string{"orig-1"}},
	}
	if err := SaveResultsToDB(dbPath, initialMuts, initialTests); err != nil {
		t.Fatalf("initial SaveResultsToDB failed: %v", err)
	}

	assertInitialIntact := func(t *testing.T) {
		t.Helper()
		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("failed to open db: %v", err)
		}
		defer func() { _ = db.Close() }()

		var mutCount, testCount, killCount int
		if err := db.QueryRow("SELECT COUNT(*) FROM selene WHERE id IN ('orig-1', 'orig-2')").Scan(&mutCount); err != nil {
			t.Fatalf("count selene failed: %v", err)
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM selene_tests WHERE test_name = 'TestAdd'").Scan(&testCount); err != nil {
			t.Fatalf("count selene_tests failed: %v", err)
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM selene_kills WHERE mutant_id = 'orig-1' AND test_name = 'TestAdd'").Scan(&killCount); err != nil {
			t.Fatalf("count selene_kills failed: %v", err)
		}
		if mutCount != 2 || testCount != 1 || killCount != 1 {
			t.Fatalf("prior rows were not preserved after rollback: selene=%d, selene_tests=%d, selene_kills=%d (want 2, 1, 1)", mutCount, testCount, killCount)
		}
	}

	t.Run("duplicate mutation primary key rolls back delete", func(t *testing.T) {
		badMuts := []MutationRecord{
			{ID: "dup", Mutator: "Arithmetic", File: "a.go", Package: "p", FunctionName: "F", Line: 1, Col: 1, Status: "survived"},
			{ID: "dup", Mutator: "Arithmetic", File: "a.go", Package: "p", FunctionName: "F", Line: 2, Col: 1, Status: "survived"},
		}
		if err := SaveResultsToDB(dbPath, badMuts, nil); err == nil {
			t.Fatalf("expected SaveResultsToDB to fail on duplicate mutation ID")
		}
		assertInitialIntact(t)
	})

	t.Run("duplicate test primary key rolls back delete", func(t *testing.T) {
		goodMuts := []MutationRecord{
			{ID: "new-1", Mutator: "Arithmetic", File: "a.go", Package: "p", FunctionName: "F", Line: 1, Col: 1, Status: "survived"},
		}
		badTests := []TestRecord{
			{TestName: "TestDup", Package: "p", Status: "zero_kills", MutationsKilled: 0},
			{TestName: "TestDup", Package: "p", Status: "zero_kills", MutationsKilled: 0},
		}
		if err := SaveResultsToDB(dbPath, goodMuts, badTests); err == nil {
			t.Fatalf("expected SaveResultsToDB to fail on duplicate test PK")
		}
		assertInitialIntact(t)
	})
}

func TestInitDB_LegacySchemaFailsFastWithoutDroppingTables(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")

	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open failed: %v", err)
	}
	legacyDDL := `
CREATE TABLE selene (
	id TEXT PRIMARY KEY,
	mutator TEXT NOT NULL,
	file TEXT NOT NULL,
	line INTEGER NOT NULL,
	col INTEGER NOT NULL,
	status TEXT NOT NULL,
	killed_by TEXT
);
CREATE TABLE selene_tests (
	test_name TEXT PRIMARY KEY,
	status TEXT NOT NULL,
	mutations_killed INTEGER NOT NULL
);
INSERT INTO selene (id, mutator, file, line, col, status, killed_by) VALUES ('legacy-1', 'Arithmetic', 'old.go', 5, 2, 'survived', '');
INSERT INTO selene_tests (test_name, status, mutations_killed) VALUES ('TestLegacy', 'zero_kills', 0);
`
	if _, err := rawDB.Exec(legacyDDL); err != nil {
		_ = rawDB.Close()
		t.Fatalf("failed to seed legacy schema: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("failed to close seed db: %v", err)
	}

	db, err := InitDB(dbPath)
	if err == nil {
		_ = db.Close()
		t.Fatalf("expected InitDB to fail fast on legacy schema, got nil error")
	}
	if !strings.Contains(err.Error(), "legacy selene schema") || !strings.Contains(err.Error(), "function_name") {
		t.Errorf("expected actionable legacy schema error, got: %v", err)
	}

	// Verify neither legacy table was dropped or modified
	checkDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("failed to reopen legacy db: %v", err)
	}
	defer func() { _ = checkDB.Close() }()

	var legacyMutID, legacyTestName string
	if err := checkDB.QueryRow("SELECT id FROM selene WHERE id = 'legacy-1'").Scan(&legacyMutID); err != nil {
		t.Fatalf("legacy selene row was lost or dropped: %v", err)
	}
	if err := checkDB.QueryRow("SELECT test_name FROM selene_tests WHERE test_name = 'TestLegacy'").Scan(&legacyTestName); err != nil {
		t.Fatalf("legacy selene_tests row was lost or dropped: %v", err)
	}
}

func TestInitDB_DirectoryPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX directory permission bits are not enforced on Windows")
	}

	parentDir := filepath.Join(t.TempDir(), "nested-db-dir")
	dbPath := filepath.Join(parentDir, "selene.db")

	db, err := InitDB(dbPath)
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	_ = db.Close()

	info, err := os.Stat(parentDir)
	if err != nil {
		t.Fatalf("failed to stat %s: %v", parentDir, err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Errorf("database directory %s mode = %04o, want 0700", parentDir, got)
	}
}

func TestQueryHelpers_PropagateRowsErr(t *testing.T) {
	t.Run("QuerySurvived", func(t *testing.T) {
		db, err := InitDB(":memory:")
		if err != nil {
			t.Fatalf("InitDB failed: %v", err)
		}
		defer func() { _ = db.Close() }()

		// Row 1 succeeds; row 2 raises a SQLite runtime error inside rows.Next()
		// so db.Query succeeds and only rows.Err() surfaces the failure.
		if _, err := db.Exec(`
			DROP VIEW selene_survived;
			CREATE VIEW selene_survived AS
				SELECT 'm1' AS id, 'mut' AS mutator, 'a.go' AS file, 'pkg' AS package, 'Fn' AS function_name, 1 AS line, 1 AS col
				UNION ALL
				SELECT json('{bad'), 'mut', 'a.go', 'pkg', 'Fn', 2, 1;
		`); err != nil {
			t.Fatalf("failed to replace selene_survived view: %v", err)
		}

		if _, err := QuerySurvived(db); err == nil {
			t.Fatalf("expected QuerySurvived to propagate rows.Err(), got nil")
		}
	})

	t.Run("QueryExcluded", func(t *testing.T) {
		db, err := InitDB(":memory:")
		if err != nil {
			t.Fatalf("InitDB failed: %v", err)
		}
		defer func() { _ = db.Close() }()

		if _, err := db.Exec(`
			DROP VIEW selene_excluded;
			CREATE VIEW selene_excluded AS
				SELECT 'm1' AS id, 'mut' AS mutator, 'a.go' AS file, 'pkg' AS package, 'Fn' AS function_name, 1 AS line, 1 AS col, 'reason' AS reason
				UNION ALL
				SELECT json('{bad'), 'mut', 'a.go', 'pkg', 'Fn', 2, 1, 'reason';
		`); err != nil {
			t.Fatalf("failed to replace selene_excluded view: %v", err)
		}

		if _, err := QueryExcluded(db); err == nil {
			t.Fatalf("expected QueryExcluded to propagate rows.Err(), got nil")
		}
	})

	t.Run("QueryZeroKillTests", func(t *testing.T) {
		db, err := InitDB(":memory:")
		if err != nil {
			t.Fatalf("InitDB failed: %v", err)
		}
		defer func() { _ = db.Close() }()

		if _, err := db.Exec(`
			DROP VIEW selene_zero_kill_tests;
			CREATE VIEW selene_zero_kill_tests AS
				SELECT 'TestA' AS test_name, 'pkg' AS package
				UNION ALL
				SELECT json('{bad'), 'pkg';
		`); err != nil {
			t.Fatalf("failed to replace selene_zero_kill_tests view: %v", err)
		}

		if _, err := QueryZeroKillTests(db); err == nil {
			t.Fatalf("expected QueryZeroKillTests to propagate rows.Err(), got nil")
		}
	})
}
