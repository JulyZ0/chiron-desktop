package stack

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBuildPgDumpArgs(t *testing.T) {
	args := BuildPgDumpArgs(5432, "chiron", `C:\backups\a.dump`)
	joined := strings.Join(args, " ")
	for _, want := range []string{"-p 5432", "-U postgres", "-d chiron", "-Fc", "-f C:\\backups\\a.dump"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args 缺少 %q：%v", want, args)
		}
	}
}

func TestBackupFileName(t *testing.T) {
	now := time.Date(2026, 12, 13, 2, 55, 0, 0, time.UTC)
	if got := BackupFileName(now); got != "chiron-20261213-025500.dump" {
		t.Fatalf("BackupFileName=%q", got)
	}
}

func TestPruneBackupsKeepsNewest(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		"chiron-20260101-000001.dump",
		"chiron-20260102-000001.dump",
		"chiron-20260103-000001.dump",
		"chiron-20260104-000001.dump",
		"chiron-20260105-000001.dump",
		"note.txt",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := PruneBackups(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 3 {
		t.Fatalf("应删除 3 份，实际 %v", removed)
	}
	for _, keep := range []string{"chiron-20260104-000001.dump", "chiron-20260105-000001.dump", "note.txt"} {
		if _, err := os.Stat(filepath.Join(dir, keep)); err != nil {
			t.Fatalf("%s 不应被删除：%v", keep, err)
		}
	}
}

func TestListDatabaseBackupsOrdersNewestFirst(t *testing.T) {
	dir := t.TempDir()
	older := filepath.Join(dir, "chiron-20260101-000001.dump")
	newer := filepath.Join(dir, "chiron-20260102-000001.dump")
	for _, path := range []string{older, newer} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(older, time.Now().Add(-time.Hour), time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	files, err := ListDatabaseBackups(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].Name != filepath.Base(newer) {
		t.Fatalf("应按时间倒序：%+v", files)
	}
}

func TestCreateDatabaseBackupRejectsMissingBinaries(t *testing.T) {
	_, err := CreateDatabaseBackup(context.Background(), BackupRunOptions{
		ResourcesDir: t.TempDir(),
		UserDataDir:  t.TempDir(),
		Port:         5432,
	})
	if err == nil {
		t.Fatal("缺少随包 PG 二进制时应报错")
	}
}
