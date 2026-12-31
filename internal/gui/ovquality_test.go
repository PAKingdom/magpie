package gui

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/settings"
)

const ovEndpoint = "/api/plugin-pages/ov-quality"

func TestOVQualityInvalidObjects(t *testing.T) {
	t.Setenv("OVQ_ADMIN_NODE", "")
	for _, raw := range []string{
		`{"spec":"x","params":{"action":"snapshot","action":null}}`,
		`{"spec":"x","params":{"action":"approve","action":"reject"}}`,
		`{"spec":"x","params":{"action":"snapshot","\u0061ction":"approve"}}`,
		`{"spec":"x","params":{"action":"snapshot","text":"a","te\u0078t":"b"}}`,
		`{"spec":"x","sp\u0065c":"y","params":{"action":"snapshot"}}`,
		`{"spec":"x","params":{},"params":{"action":"snapshot"}}`,
		`{"Spec":"x","params":{"action":"snapshot"}}`,
		`{"spec":"x","Params":{"action":"snapshot"}}`,
		`{"spec":"x","extra":0,"params":{"action":"snapshot"}}`,
		`{"spec":"x","params":{"action":"snapshot","page":null}}`,
		`{"spec":"x","params":{"action":"snapshot","ticket":null}}`,
		`{"spec":"x","params":[]}`,
		`{"spec":"x","params":{"action":"snapshot"}]`,
		`{"spec":"x","params":{"action":"snapshot"}} {}`,
		`{"spec":"x","params":{"action":"snapshot"}} !`,
	} {
		r := httptest.NewRequest("POST", ovEndpoint, strings.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		ovQuality(w, r)
		if w.Code != 400 {
			t.Errorf("%s: status %d, want 400", raw, w.Code)
		}
	}
}

func TestOVQualityOutputAtLimit(t *testing.T) {
	canceled := false
	out := ovQualityOutput{cancel: func() { canceled = true }}
	const limit = 4 << 20
	if n, err := out.Write(make([]byte, limit)); n != limit || err != nil || canceled || out.buf.Len() != limit {
		t.Fatalf("at limit: wrote %d, err %v, canceled %t, buffered %d", n, err, canceled, out.buf.Len())
	}
	if n, err := out.Write([]byte{'x'}); n != 0 || err == nil || !canceled || out.buf.Len() != limit {
		t.Fatalf("over limit: wrote %d, err %v, canceled %t, buffered %d", n, err, canceled, out.buf.Len())
	}
}

func TestOVQuality(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("requires Node")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", dir)
	if settings.Dir() != filepath.Join(dir, "magpie") {
		t.Fatal("config not isolated")
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	spec, _ := json.Marshal(dir)
	install := func(entry string) { write(filepath.Join(settings.Dir(), "plugins.json"), `{"plugins":[`+entry+`]}`) }
	entry := `{"spec":` + string(spec) + `}`
	install(entry)
	manifest := filepath.Join(dir, "package.json")
	pkg := `{"name":"ov-quality","magpie":{"page":{"file":"page/index.html"}}}`
	write(manifest, pkg)
	write(filepath.Join(dir, "page", "index.html"), "ok")
	script := filepath.Join(dir, "admin.mjs")
	write(script, `import fs from 'node:fs';
 if (process.env.NODE_OPTIONS || process.env.UNRELATED || process.env.OV_QUALITY_OWNER !== 'fixture' || !fs.existsSync('page/index.html')) process.exit(1);
 process.stdout.write(fs.readFileSync(0));`)
	t.Setenv("UNRELATED", "private")
	t.Setenv("NODE_OPTIONS", "--invalid")
	t.Setenv("OV_QUALITY_OWNER", "fixture")
	t.Setenv("OV_QUALITY_STORE_KEY", "fixture-store-secret")
	t.Setenv("OV_QUALITY_API_KEY", "fixture-api-secret")
	t.Setenv("OVQ_ADMIN_DIR", dir)
	t.Setenv("OVQ_ADMIN_NODE", node)
	t.Setenv("OVQ_ADMIN_SPEC", dir)
	h := pageMux()
	body := func(params string) string { return `{"spec":` + string(spec) + `,"params":` + params + `}` }
	post := func(raw string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", ovEndpoint, strings.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		w := do(h, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "secret") {
			t.Fatalf("status %d, want %d, cache %q or unsafe response", w.Code, want, w.Header().Get("Cache-Control"))
		}
		if want == 200 && w.Body.String() != strings.TrimSuffix(strings.SplitN(raw, `"params":`, 2)[1], "}") {
			t.Fatal("changed params")
		}
	}
	good := body(`{"action":"snapshot", "filter":"abc","page":2,"ticket":"abc","text":"hello"}`)
	post(good, 200)
	post(body(`{"action":"exec"}`), 400)
	post(body(`{"action":"exec","Action":"snapshot"}`), 400)
	post(body(`{"action":"approve","TICKET":"abc"}`), 400)
	post(`{"spec":"other","params":{"action":"snapshot"}}`, 403)
	t.Setenv("OVQ_ADMIN_SPEC", "")
	post(good, 403)
	t.Setenv("OVQ_ADMIN_SPEC", dir)
	// A post-read size check would let the child finish writing all 8 MiB.
	write(script, `import fs from 'node:fs';
 fs.writeFileSync(1, '{}' + ' '.repeat(8 << 20));
 fs.writeFileSync('finished', 'yes');`)
	post(good, 502)
	if _, err := os.Stat(filepath.Join(dir, "finished")); !os.IsNotExist(err) {
		t.Fatalf("expected oversized stdout to be interrupted, marker stat: %v", err)
	}
	install(`{"spec":` + string(spec) + `,"off":true}`)
	post(good, 403)
}
