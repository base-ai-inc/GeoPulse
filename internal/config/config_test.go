package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDotEnvHandlesBOMAndQuotes(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".env")
	content := string(rune(0xFEFF)) + "GP_TEST_A=one\n# comment\nGP_TEST_B=\"two words\"\nexport GP_TEST_C='three'\n"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GP_TEST_C", "preset") // existing env wins
	os.Unsetenv("GP_TEST_A")
	os.Unsetenv("GP_TEST_B")
	t.Cleanup(func() { os.Unsetenv("GP_TEST_A"); os.Unsetenv("GP_TEST_B") })

	if err := LoadDotEnv(p); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"GP_TEST_A": "one", "GP_TEST_B": "two words", "GP_TEST_C": "preset"} {
		if got := os.Getenv(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}
