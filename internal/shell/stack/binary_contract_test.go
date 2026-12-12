package stack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeContractFixture(t *testing.T, dir, rel, content string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeContractLock(t *testing.T, dir string, lock BinaryLock) {
	t.Helper()
	raw, err := json.Marshal(lock)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, BinaryLockName), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyBinaryContractOK(t *testing.T) {
	dir := t.TempDir()
	writeContractFixture(t, dir, "pg/bin/initdb.exe", "abc")
	sum := sha256.Sum256([]byte("abc"))
	writeContractLock(t, dir, BinaryLock{
		Version: 1,
		Files: map[string]BinaryLockFile{
			"pg/bin/initdb.exe": {SHA256: hex.EncodeToString(sum[:]), Size: 3},
		},
	})

	if err := VerifyBinaryContract(dir); err != nil {
		t.Fatalf("契约应当通过：%v", err)
	}
}

func TestVerifyBinaryContractMismatch(t *testing.T) {
	dir := t.TempDir()
	writeContractFixture(t, dir, "pg/bin/initdb.exe", "abc")
	writeContractLock(t, dir, BinaryLock{
		Version: 1,
		Files: map[string]BinaryLockFile{
			"pg/bin/initdb.exe": {SHA256: "deadbeef", Size: 3},
		},
	})

	err := VerifyBinaryContract(dir)
	if CodeOf(err) != CodeBinaryContractMismatch {
		t.Fatalf("应返回 binary_contract_mismatch，实际 %v", err)
	}
}

func TestVerifyBinaryContractMissingLock(t *testing.T) {
	if err := VerifyBinaryContract(t.TempDir()); !errors.Is(err, ErrBinaryLockMissing) {
		t.Fatalf("缺少 lock 应返回 ErrBinaryLockMissing，实际 %v", err)
	}
}

func TestVerifyBinaryContractRejectsEscapingPath(t *testing.T) {
	dir := t.TempDir()
	writeContractFixture(t, dir, "pg/bin/initdb.exe", "abc")
	writeContractLock(t, dir, BinaryLock{
		Version: 1,
		Files: map[string]BinaryLockFile{
			"../escape.exe": {SHA256: "deadbeef"},
		},
	})

	err := VerifyBinaryContract(dir)
	if CodeOf(err) != CodeBinaryContractMismatch {
		t.Fatalf("路径逃逸应被拒绝，实际 %v", err)
	}
}
