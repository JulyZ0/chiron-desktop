package runtime

import (
	"archive/zip"
	"os"
	"testing"
)

// writeZip 造一个 zip，entries 是 name → content。
func writeZip(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for name, content := range entries {
		entry, createErr := writer.Create(name)
		if createErr != nil {
			t.Fatal(createErr)
		}
		if _, writeErr := entry.Write([]byte(content)); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

// writeZipWithSymlink 造一个含符号链接条目的 zip（用于验证拒绝逻辑）。
func writeZipWithSymlink(t *testing.T, path string) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	header := &zip.FileHeader{Name: "link", Method: zip.Store}
	header.SetMode(os.ModeSymlink | 0o777)
	entry, createErr := writer.CreateHeader(header)
	if createErr != nil {
		t.Fatal(createErr)
	}
	if _, writeErr := entry.Write([]byte("/etc/passwd")); writeErr != nil {
		t.Fatal(writeErr)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}
