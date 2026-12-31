package gui

import (
	"encoding/json"
	"github.com/yetone/magpie/internal/appdir"
	"github.com/yetone/magpie/internal/settings"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Explicitly opt into a trusted local checkout. No real user data or remote publication.
func TestOVQualityLocalPlugin(t *testing.T) {
	dir := appdir.Getenv("OVQ_TEST_CHECKOUT")
	if dir == "" {
		t.Skip("set OVQ_TEST_CHECKOUT to a trusted built checkout")
	}
	dir = filepath.Clean(dir)
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	if settings.Dir() != filepath.Join(root, "magpie") {
		t.Fatal("isolation required")
	}
	for k, v := range map[string]string{"OVQ_ADMIN_DIR": dir, "OVQ_ADMIN_SPEC": dir, "OVQ_ADMIN_NODE": node, "OV_QUALITY_DIR": filepath.Join(root, "pool"), "OV_QUALITY_STORE_KEY": strings.Repeat("ab", 32), "OV_QUALITY_OWNER": "fixture", "OV_QUALITY_API_KEY": "", "OV_QUALITY_URL": "", "OV_QUALITY_PUBLISH": ""} {
		t.Setenv(k, v)
	}
	spec, _ := json.Marshal(dir)
	if err := os.MkdirAll(settings.Dir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(settings.Dir(), "plugins.json"), []byte(`{"plugins":[{"spec":`+string(spec)+`}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	h := pageMux()
	req := httptest.NewRequest("POST", ovEndpoint, strings.NewReader(`{"spec":`+string(spec)+`,"params":{"action":"snapshot","page":0,"filter":"all"}}`))
	req.Header.Set("Content-Type", "application/json")
	w := do(h, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"publishEnabled":false`) || !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatalf("unexpected admin response %d", w.Code)
	}
}
