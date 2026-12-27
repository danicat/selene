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
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

// MutationRecord represents a single mutation test outcome.
type MutationRecord struct {
	ID           string   `json:"id"`
	Mutator      string   `json:"mutator"`
	File         string   `json:"file"`
	Package      string   `json:"package,omitempty"`
	FunctionName string   `json:"function_name,omitempty"`
	Line         int      `json:"line"`
	Col          int      `json:"col"`
	Status       string   `json:"status"` // 'killed', 'survived', 'uncovered', 'timeout', 'build_failure', 'excluded'
	KilledBy     []string `json:"killed_by,omitempty"`
}

// TestRecord represents effectiveness metrics for a test.
type TestRecord struct {
	TestName        string   `json:"test_name"`
	Package         string   `json:"package"`
	Status          string   `json:"status"` // 'good', 'zero_kills', 'not_run'
	MutationsKilled int      `json:"mutations_killed"`
	KilledMutantIDs []string `json:"killed_mutant_ids,omitempty"`
}

// SummaryRecord represents the aggregated mutation outcome metrics from selene_summary.
type SummaryRecord struct {
	TotalMutations int `json:"total_mutations"`
	Killed         int `json:"killed"`
	Survived       int `json:"survived"`
	Uncovered      int `json:"uncovered"`
	Timeouts       int `json:"timeouts"`
	SafetyExcluded int `json:"safety_excluded"`
}

// SchemaDDL defines the SQLite tables and diagnosis views for Selene.
const SchemaDDL = `
CREATE TABLE IF NOT EXISTS selene (
    id TEXT PRIMARY KEY,
    mutator TEXT NOT NULL,
    file TEXT NOT NULL,
    package TEXT NOT NULL DEFAULT '',
    function_name TEXT NOT NULL DEFAULT '',
    line INTEGER NOT NULL,
    col INTEGER NOT NULL,
    status TEXT NOT NULL,
    killed_by TEXT
);

CREATE TABLE IF NOT EXISTS selene_tests (
    test_name TEXT NOT NULL,
    package TEXT NOT NULL,
    status TEXT NOT NULL,
    mutations_killed INTEGER NOT NULL,
    killed_mutant_ids TEXT,
    PRIMARY KEY (package, test_name)
);

CREATE TABLE IF NOT EXISTS selene_kills (
    mutant_id TEXT NOT NULL,
    package TEXT NOT NULL,
    test_name TEXT NOT NULL,
    PRIMARY KEY (mutant_id, package, test_name)
);

DROP VIEW IF EXISTS selene_survived;
CREATE VIEW selene_survived AS
    SELECT id, mutator, file, package, function_name, line, col FROM selene WHERE status = 'survived';

DROP VIEW IF EXISTS selene_excluded;
CREATE VIEW selene_excluded AS
    SELECT id, mutator, file, package, function_name, line, col, killed_by as reason FROM selene WHERE status = 'excluded';

DROP VIEW IF EXISTS selene_zero_kill_tests;
CREATE VIEW selene_zero_kill_tests AS
    SELECT test_name, package FROM selene_tests WHERE mutations_killed = 0;

DROP VIEW IF EXISTS selene_summary;
CREATE VIEW selene_summary AS
    SELECT 
        count(*) as total_mutations,
        sum(case when status = 'killed' then 1 else 0 end) as killed,
        sum(case when status = 'survived' then 1 else 0 end) as survived,
        sum(case when status = 'uncovered' then 1 else 0 end) as uncovered,
        sum(case when status = 'timeout' then 1 else 0 end) as timeouts,
        sum(case when status = 'excluded' then 1 else 0 end) as safety_excluded
    FROM selene;
`

const dbDirPerm = 0o700

// migrateLegacySchema checks whether an existing selene table predates the
// package, function_name, and composite primary key schema and fails fast
// with an actionable error instead of silently dropping data.
func migrateLegacySchema(db *sql.DB) error {
	rows, err := db.Query("PRAGMA table_info(selene)")
	if err != nil {
		return err
	}
	var hasTable, hasFuncName bool
	for rows.Next() {
		hasTable = true
		var cid, notnull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return err
		}
		if name == "function_name" {
			hasFuncName = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	if hasTable && !hasFuncName {
		return fmt.Errorf("legacy selene schema detected (table 'selene' is missing required column 'function_name'): back up or remove the legacy database before re-running")
	}
	return nil
}

// InitDB opens a SQLite database and initializes the Selene tables and views.
func InitDB(dbPath string) (*sql.DB, error) {
	if dbPath != ":memory:" && !strings.HasPrefix(dbPath, "file:") {
		dir := filepath.Dir(dbPath)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, dbDirPerm); err != nil {
				return nil, fmt.Errorf("failed to create directory for database: %w", err)
			}
		}
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	if err := migrateLegacySchema(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to migrate legacy schema: %w", err)
	}

	if _, err := db.Exec(SchemaDDL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to initialize schema: %w", err)
	}

	return db, nil
}

// WriteResults inserts mutation records, test records, and selene_kills inside a single SQLite transaction.
// It uses strict INSERT INTO (without OR REPLACE) so primary key collisions fail fast.
func WriteResults(db *sql.DB, mutations []MutationRecord, tests []TestRecord) error {
	return writeResults(db, false, mutations, tests)
}

func writeResults(db *sql.DB, clearExisting bool, mutations []MutationRecord, tests []TestRecord) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if clearExisting {
		if _, err := tx.Exec("DELETE FROM selene_kills; DELETE FROM selene_tests; DELETE FROM selene;"); err != nil {
			return fmt.Errorf("failed to clear existing selene results: %w", err)
		}
	}

	type killKey struct {
		mutantID string
		pkg      string
		testName string
	}
	seenKills := make(map[killKey]bool)
	var killRows []killKey

	if len(mutations) > 0 {
		stmtMut, err := tx.Prepare(`
			INSERT INTO selene (id, mutator, file, package, function_name, line, col, status, killed_by)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		`)
		if err != nil {
			return fmt.Errorf("failed to prepare mutation statement: %w", err)
		}
		defer func() { _ = stmtMut.Close() }()

		for _, m := range mutations {
			killedBy := strings.Join(m.KilledBy, ",")
			if _, err := stmtMut.Exec(m.ID, m.Mutator, m.File, m.Package, m.FunctionName, m.Line, m.Col, m.Status, killedBy); err != nil {
				return fmt.Errorf("failed to insert mutation record %s: %w", m.ID, err)
			}
			if m.Status == "killed" {
				for _, tn := range m.KilledBy {
					tn = strings.TrimSpace(tn)
					if tn == "" {
						continue
					}
					k := killKey{mutantID: m.ID, pkg: m.Package, testName: tn}
					if !seenKills[k] {
						seenKills[k] = true
						killRows = append(killRows, k)
					}
				}
			}
		}
	}

	if len(tests) > 0 {
		stmtTest, err := tx.Prepare(`
			INSERT INTO selene_tests (test_name, package, status, mutations_killed, killed_mutant_ids)
			VALUES (?, ?, ?, ?, ?)
		`)
		if err != nil {
			return fmt.Errorf("failed to prepare test statement: %w", err)
		}
		defer func() { _ = stmtTest.Close() }()

		for _, t := range tests {
			killedIDs := strings.Join(t.KilledMutantIDs, ",")
			if _, err := stmtTest.Exec(t.TestName, t.Package, t.Status, t.MutationsKilled, killedIDs); err != nil {
				return fmt.Errorf("failed to insert test record (%s, %s): %w", t.Package, t.TestName, err)
			}
			for _, mutID := range t.KilledMutantIDs {
				mutID = strings.TrimSpace(mutID)
				if mutID == "" {
					continue
				}
				k := killKey{mutantID: mutID, pkg: t.Package, testName: t.TestName}
				if !seenKills[k] {
					seenKills[k] = true
					killRows = append(killRows, k)
				}
			}
		}
	}

	if len(killRows) > 0 {
		stmtKill, err := tx.Prepare(`
			INSERT INTO selene_kills (mutant_id, package, test_name)
			VALUES (?, ?, ?)
		`)
		if err != nil {
			return fmt.Errorf("failed to prepare selene_kills statement: %w", err)
		}
		defer func() { _ = stmtKill.Close() }()

		for _, kr := range killRows {
			if _, err := stmtKill.Exec(kr.mutantID, kr.pkg, kr.testName); err != nil {
				return fmt.Errorf("failed to insert selene_kills record (%s, %s, %s): %w", kr.mutantID, kr.pkg, kr.testName, err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}

// SaveResultsToDB opens the SQLite database at dbPath, atomically clears previous Selene session rows
// and inserts the new batch inside a single transaction, then closes the database.
func SaveResultsToDB(dbPath string, mutations []MutationRecord, tests []TestRecord) error {
	db, err := InitDB(dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	return writeResults(db, true, mutations, tests)
}

// ReadAllTestsFromDB reads (package, test) rows from the TestQuery all_tests table if present in dbPath.
func ReadAllTestsFromDB(dbPath string) ([]PackageTest, error) {
	if dbPath == "" || dbPath == ":memory:" {
		return nil, nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()

	var tableName string
	err = db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name='all_tests'").Scan(&tableName)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	rows, err := db.Query("SELECT DISTINCT package, test FROM all_tests WHERE test IS NOT NULL AND test != ''")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var result []PackageTest
	for rows.Next() {
		var pt PackageTest
		if err := rows.Scan(&pt.Package, &pt.TestName); err != nil {
			return nil, err
		}
		result = append(result, pt)
	}
	return result, rows.Err()
}

// QuerySummary executes a query on selene_summary and returns the aggregated metrics.
func QuerySummary(db *sql.DB) (*SummaryRecord, error) {
	row := db.QueryRow("SELECT total_mutations, killed, survived, uncovered, timeouts, safety_excluded FROM selene_summary")
	var s SummaryRecord
	var killed, survived, uncovered, timeouts, safetyExcluded sql.NullInt64
	if err := row.Scan(&s.TotalMutations, &killed, &survived, &uncovered, &timeouts, &safetyExcluded); err != nil {
		return nil, fmt.Errorf("failed to query selene_summary: %w", err)
	}
	if killed.Valid {
		s.Killed = int(killed.Int64)
	}
	if survived.Valid {
		s.Survived = int(survived.Int64)
	}
	if uncovered.Valid {
		s.Uncovered = int(uncovered.Int64)
	}
	if timeouts.Valid {
		s.Timeouts = int(timeouts.Int64)
	}
	if safetyExcluded.Valid {
		s.SafetyExcluded = int(safetyExcluded.Int64)
	}
	return &s, nil
}

// QuerySurvived queries the selene_survived view.
func QuerySurvived(db *sql.DB) ([]MutationRecord, error) {
	rows, err := db.Query("SELECT id, mutator, file, package, function_name, line, col FROM selene_survived")
	if err != nil {
		return nil, fmt.Errorf("failed to query selene_survived: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var records []MutationRecord
	for rows.Next() {
		var r MutationRecord
		if err := rows.Scan(&r.ID, &r.Mutator, &r.File, &r.Package, &r.FunctionName, &r.Line, &r.Col); err != nil {
			return nil, fmt.Errorf("failed to scan selene_survived row: %w", err)
		}
		r.Status = "survived"
		records = append(records, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating selene_survived rows: %w", err)
	}
	return records, nil
}

// QueryExcluded queries the selene_excluded view.
func QueryExcluded(db *sql.DB) ([]MutationRecord, error) {
	rows, err := db.Query("SELECT id, mutator, file, package, function_name, line, col, reason FROM selene_excluded")
	if err != nil {
		return nil, fmt.Errorf("failed to query selene_excluded: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var records []MutationRecord
	for rows.Next() {
		var r MutationRecord
		var reason sql.NullString
		if err := rows.Scan(&r.ID, &r.Mutator, &r.File, &r.Package, &r.FunctionName, &r.Line, &r.Col, &reason); err != nil {
			return nil, fmt.Errorf("failed to scan selene_excluded row: %w", err)
		}
		r.Status = "excluded"
		if reason.Valid {
			r.KilledBy = []string{reason.String}
		}
		records = append(records, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating selene_excluded rows: %w", err)
	}
	return records, nil
}

// QueryZeroKillTests queries the selene_zero_kill_tests view.
func QueryZeroKillTests(db *sql.DB) ([]TestRecord, error) {
	rows, err := db.Query("SELECT test_name, package FROM selene_zero_kill_tests")
	if err != nil {
		return nil, fmt.Errorf("failed to query selene_zero_kill_tests: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var records []TestRecord
	for rows.Next() {
		var r TestRecord
		if err := rows.Scan(&r.TestName, &r.Package); err != nil {
			return nil, fmt.Errorf("failed to scan selene_zero_kill_tests row: %w", err)
		}
		r.Status = "zero_kills"
		records = append(records, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating selene_zero_kill_tests rows: %w", err)
	}
	return records, nil
}

// Database provides a high-level client for Selene's SQLite database operations.
type Database struct {
	path string
}

// NewDatabase constructs a Database handler for the given SQLite file path.
func NewDatabase(path string) *Database {
	return &Database{path: path}
}

// WriteResults writes mutation and test records to the database (alias for SaveResults).
func (d *Database) WriteResults(mutations []MutationRecord, tests []TestRecord) error {
	return d.SaveResults(mutations, tests)
}

// SaveResults persists mutation outcomes and test records to the database.
func (d *Database) SaveResults(mutations []MutationRecord, tests []TestRecord) error {
	return SaveResultsToDB(d.path, mutations, tests)
}

// QuerySummary retrieves summary metrics from the selene_summary view.
func (d *Database) QuerySummary() (*SummaryRecord, error) {
	db, err := InitDB(d.path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	return QuerySummary(db)
}

// QuerySurvived retrieves all surviving mutation records from the selene_survived view.
func (d *Database) QuerySurvived() ([]MutationRecord, error) {
	db, err := InitDB(d.path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	return QuerySurvived(db)
}

// QueryZeroKillTests retrieves all non-assertive tests from the selene_zero_kill_tests view.
func (d *Database) QueryZeroKillTests() ([]TestRecord, error) {
	db, err := InitDB(d.path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	return QueryZeroKillTests(db)
}
