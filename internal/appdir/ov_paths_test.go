package appdir

import "testing"

func TestOVQualityRelativePaths(t *testing.T) {
	for _, key := range []string{"OVQ_ADMIN_DIR", "OVQ_TEST_CHECKOUT"} {
		t.Setenv(key, "relative/path")
		if Getenv(key) != "" {
			t.Errorf("accepted relative %s", key)
		}
	}
}
