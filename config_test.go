package main

import (
	"os"
	"testing"
)

func TestConfiguration(t *testing.T) {
	file := t.TempDir() + "/key"
	if e := os.WriteFile(file, []byte("test-file-secret\r\n"), 0600); e != nil {
		t.Fatal(e)
	}
	t.Setenv("NEXUS_API_KEY_FILE", file)
	t.Setenv("NEXUS_API_KEY", "")
	t.Setenv("NEXUS_LISTEN", "")
	if key, addr, e := config(); e != nil || key != "test-file-secret" || addr != "127.0.0.1:8080" {
		t.Fatal(addr, e)
	}
	t.Setenv("NEXUS_API_KEY", "another-key-secret")
	if _, _, e := config(); e == nil {
		t.Fatal("two key sources")
	}
	t.Setenv("NEXUS_API_KEY_FILE", "")
	t.Setenv("NEXUS_LISTEN", ":8080")
	if _, _, e := config(); e == nil {
		t.Fatal("implicit wildcard")
	}
}
