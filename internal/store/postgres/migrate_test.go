package postgres

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"pgregory.net/rapid"
)

// TestEmbeddedMigrationsAreComplete проверяет встроенный набор: версии по
// возрастанию, контрольные суммы SHA-256 и наличие всех таблиц схемы в up и
// down.
func TestEmbeddedMigrationsAreComplete(t *testing.T) {
	migs, err := Migrations()
	if err != nil {
		t.Fatalf("Migrations: %v", err)
	}
	if len(migs) == 0 {
		t.Fatal("no embedded migrations")
	}
	hexSum := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for i, m := range migs {
		if i > 0 && m.Version <= migs[i-1].Version {
			t.Errorf("versions not strictly increasing: %d after %d", m.Version, migs[i-1].Version)
		}
		if !hexSum.MatchString(m.Checksum) {
			t.Errorf("migration %d checksum %q is not a sha256 hex", m.Version, m.Checksum)
		}
	}
	up, down := migs[0].Up, migs[0].Down
	tests := []struct {
		table   string
		snippet string
	}{
		{"raw_telemetry", "payload_sha256"},
		{"dedup_ledger", "PRIMARY KEY (tenant_id, source_id, event_id)"},
		{"ledger_conflicts", "original_payload_sha256"},
		{"observations", "geometry(Point, 4326)"},
		{"verdict_revisions", "PRIMARY KEY (trip_id, revision)"},
		{"outbox", "published_at"},
	}
	for _, tc := range tests {
		t.Run(tc.table, func(t *testing.T) {
			if !strings.Contains(up, "CREATE TABLE "+tc.table+" (") {
				t.Errorf("up migration does not create %s", tc.table)
			}
			if !strings.Contains(up, tc.snippet) {
				t.Errorf("up migration lacks %q", tc.snippet)
			}
			if !strings.Contains(down, "DROP TABLE IF EXISTS "+tc.table+";") {
				t.Errorf("down migration does not drop %s", tc.table)
			}
		})
	}
}

// TestRevisionTenantMigration проверяет миграцию цепочки ревизий на ключ
// (tenant_id, trip_id, revision): арендатор заполняется из payload с
// отключением запрета изменения только на время заполнения, первичный и
// внешний ключи включают арендатора, откат возвращает прежние ключи.
func TestRevisionTenantMigration(t *testing.T) {
	migs, err := Migrations()
	if err != nil {
		t.Fatal(err)
	}
	var m *Migration
	for i := range migs {
		if migs[i].Name == "revision_tenant" {
			m = &migs[i]
		}
	}
	if m == nil {
		t.Fatal("migration revision_tenant not embedded")
	}
	for _, want := range []string{
		"PRIMARY KEY (tenant_id, trip_id, revision)",
		"FOREIGN KEY (tenant_id, trip_id, supersedes)",
		"DISABLE TRIGGER verdict_revisions_append_only",
		"ENABLE TRIGGER verdict_revisions_append_only",
		"payload->>'tenant_id'",
	} {
		if !strings.Contains(m.Up, want) {
			t.Errorf("up migration lacks %q", want)
		}
	}
	if strings.Index(m.Up, "ENABLE TRIGGER") < strings.Index(m.Up, "UPDATE verdict_revisions") {
		t.Error("append-only trigger must be enabled again after the backfill")
	}
	for _, want := range []string{"PRIMARY KEY (trip_id, revision)", "DROP COLUMN tenant_id"} {
		if !strings.Contains(m.Down, want) {
			t.Errorf("down migration lacks %q", want)
		}
	}
}

// TestEvidenceChainMigration проверяет миграции волны 5 (бэклог 22,
// product-19): история наблюдений получает построчный запрет изменения,
// каждая неизменяемая таблица - запрет TRUNCATE, новые таблицы реестров и
// наряда неизменяемы, а откат снимает триггеры в обратном порядке.
func TestEvidenceChainMigration(t *testing.T) {
	migs, err := Migrations()
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Migration{}
	all := ""
	for _, m := range migs {
		byName[m.Name] = m
		all += m.Up
	}
	ev, ok := byName["evidence_chain"]
	if !ok {
		t.Fatal("migration evidence_chain not embedded")
	}
	for _, want := range []string{
		"CREATE TRIGGER observations_append_only\n    BEFORE UPDATE OR DELETE ON observations",
		"CREATE TRIGGER verdict_revisions_guard\n    BEFORE INSERT ON verdict_revisions",
		"USING ERRCODE = '" + sqlstateLifecycleRegression + "'",
		"USING ERRCODE = '" + sqlstateChainLink + "'",
	} {
		if !strings.Contains(ev.Up, want) {
			t.Errorf("evidence_chain up lacks %q", want)
		}
	}
	for _, tbl := range []string{"raw_telemetry", "dedup_ledger", "observations", "verdict_revisions", "beacon_visits", "audit_log",
		"policy_versions", "plan_versions", "device_bindings", "vehicle_assignments", "storage_settings"} {
		if !strings.Contains(all, "CREATE TRIGGER "+tbl+"_no_truncate\n    BEFORE TRUNCATE ON "+tbl) {
			t.Errorf("table %s has no TRUNCATE guard", tbl)
		}
		if tbl != "observations" && tbl != "verdict_revisions" && !strings.Contains(all, "BEFORE UPDATE OR DELETE ON "+tbl) {
			t.Errorf("table %s has no append-only trigger", tbl)
		}
	}
	if !strings.Contains(byName["outbox_retention"].Up, "track_retention_days = 0 OR track_retention_days >= 365") {
		t.Error("retention setting allows less than a year")
	}
	if strings.Index(ev.Down, "DROP TRIGGER observations_append_only") < strings.Index(ev.Down, "DROP TRIGGER raw_telemetry_no_truncate") {
		t.Error("evidence_chain down must drop triggers in reverse order")
	}
}

// TestLoadMigrationsValidation проверяет порядок версий и отказ при неполной
// паре файлов, неверном имени, расхождении имён, пустом файле, нулевой и
// повторной версии.
func TestLoadMigrationsValidation(t *testing.T) {
	file := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	tests := []struct {
		name    string
		files   fstest.MapFS
		wantErr string
		want    []int64
	}{
		{
			name: "sorted by numeric version",
			files: fstest.MapFS{
				"m/0010_b.up.sql": file("SELECT 10;"), "m/0010_b.down.sql": file("SELECT -10;"),
				"m/0002_a.up.sql": file("SELECT 2;"), "m/0002_a.down.sql": file("SELECT -2;"),
			},
			want: []int64{2, 10},
		},
		{
			name:    "missing down",
			files:   fstest.MapFS{"m/0001_a.up.sql": file("SELECT 1;")},
			wantErr: "needs both up and down",
		},
		{
			name:    "unexpected file name",
			files:   fstest.MapFS{"m/init.sql": file("SELECT 1;")},
			wantErr: "unexpected migration file",
		},
		{
			name: "name mismatch",
			files: fstest.MapFS{
				"m/0001_a.up.sql": file("SELECT 1;"), "m/0001_b.down.sql": file("SELECT 1;"),
			},
			wantErr: "has names",
		},
		{
			name: "empty file",
			files: fstest.MapFS{
				"m/0001_a.up.sql": file(" \n"), "m/0001_a.down.sql": file("SELECT 1;"),
			},
			wantErr: "empty migration file",
		},
		{
			name: "zero version",
			files: fstest.MapFS{
				"m/0000_a.up.sql": file("SELECT 1;"), "m/0000_a.down.sql": file("SELECT 1;"),
			},
			wantErr: "invalid migration version",
		},
		{
			name: "duplicate version with leading zeros",
			files: fstest.MapFS{
				"m/0001_a.up.sql": file("SELECT 1;"), "m/0001_a.down.sql": file("SELECT 1;"),
				"m/00001_a.up.sql": file("SELECT 1;"),
			},
			wantErr: "duplicate up migration",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := LoadMigrations(tc.files, "m")
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadMigrations: %v", err)
			}
			var versions []int64
			for _, m := range got {
				versions = append(versions, m.Version)
			}
			if fmt.Sprint(versions) != fmt.Sprint(tc.want) {
				t.Errorf("versions = %v, want %v", versions, tc.want)
			}
		})
	}
}

// TestLoadMigrationsChecksumIgnoresCRLF проверяет, что перевод строк CRLF не
// меняет контрольную сумму миграции.
func TestLoadMigrationsChecksumIgnoresCRLF(t *testing.T) {
	lf := fstest.MapFS{
		"m/0001_a.up.sql":   {Data: []byte("CREATE TABLE a (id int);\nCREATE TABLE b (id int);\n")},
		"m/0001_a.down.sql": {Data: []byte("DROP TABLE a;\n")},
	}
	crlf := fstest.MapFS{
		"m/0001_a.up.sql":   {Data: []byte("CREATE TABLE a (id int);\r\nCREATE TABLE b (id int);\r\n")},
		"m/0001_a.down.sql": {Data: []byte("DROP TABLE a;\r\n")},
	}
	a, err := LoadMigrations(lf, "m")
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadMigrations(crlf, "m")
	if err != nil {
		t.Fatal(err)
	}
	if a[0].Checksum != b[0].Checksum {
		t.Errorf("checksum differs between LF %s and CRLF %s", a[0].Checksum, b[0].Checksum)
	}
}

// TestLoadMigrationsOrderProperty проверяет свойство: для любого набора
// различных версий миграции возвращаются по возрастанию со своим текстом.
func TestLoadMigrationsOrderProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		versions := rapid.SliceOfNDistinct(rapid.Int64Range(1, 99999), 1, 20, rapid.ID[int64]).Draw(t, "versions")
		files := fstest.MapFS{}
		for _, v := range versions {
			files[fmt.Sprintf("m/%05d_step.up.sql", v)] = &fstest.MapFile{Data: []byte(fmt.Sprintf("SELECT %d;", v))}
			files[fmt.Sprintf("m/%05d_step.down.sql", v)] = &fstest.MapFile{Data: []byte(fmt.Sprintf("SELECT -%d;", v))}
		}
		got, err := LoadMigrations(files, "m")
		if err != nil {
			t.Fatalf("LoadMigrations: %v", err)
		}
		if len(got) != len(versions) {
			t.Fatalf("got %d migrations, want %d", len(got), len(versions))
		}
		for i := range got {
			if i > 0 && got[i].Version <= got[i-1].Version {
				t.Fatalf("not ascending at %d: %d after %d", i, got[i].Version, got[i-1].Version)
			}
			if got[i].Up != fmt.Sprintf("SELECT %d;", got[i].Version) {
				t.Fatalf("migration %d has foreign up text %q", got[i].Version, got[i].Up)
			}
		}
	})
}

// TestNewMigratorSortsAndCopies проверяет, что NewMigrator упорядочивает копию
// набора и не меняет срез вызывающего.
func TestNewMigratorSortsAndCopies(t *testing.T) {
	in := []Migration{{Version: 3, Name: "c"}, {Version: 1, Name: "a"}, {Version: 2, Name: "b"}}
	m := NewMigrator(nil, in)
	if in[0].Version != 3 {
		t.Fatal("NewMigrator reordered the caller's slice")
	}
	for i, want := range []int64{1, 2, 3} {
		if m.migrations[i].Version != want {
			t.Fatalf("migrations[%d] = %d, want %d", i, m.migrations[i].Version, want)
		}
	}
	if _, ok := m.find(2); !ok {
		t.Error("find(2) = false")
	}
	if _, ok := m.find(4); ok {
		t.Error("find(4) = true")
	}
}

// TestCheckDrift проверяет обнаружение неизвестной и изменённой применённой
// миграции.
func TestCheckDrift(t *testing.T) {
	m := NewMigrator(nil, []Migration{{Version: 1, Name: "core", Checksum: "aa"}})
	tests := []struct {
		name    string
		applied []appliedMigration
		drift   bool
	}{
		{"nothing applied", nil, false},
		{"same checksum", []appliedMigration{{version: 1, name: "core", checksum: "aa"}}, false},
		{"changed checksum", []appliedMigration{{version: 1, name: "core", checksum: "bb"}}, true},
		{"unknown version", []appliedMigration{{version: 2, name: "later", checksum: "cc"}}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := m.checkDrift(tc.applied)
			if got := errors.Is(err, ErrMigrationDrift); got != tc.drift || (err != nil) != tc.drift {
				t.Fatalf("checkDrift error = %v, want drift %v", err, tc.drift)
			}
		})
	}
}
