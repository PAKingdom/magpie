package gui

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/yetone/magpie/internal/appdir"
	"github.com/yetone/magpie/internal/proc"
)

// Only a pinned local install in an administrator-controlled directory can run.
// Nothing from a page is used to construct the executable, path or environment.
func ovTrusted(spec, dir string) bool {
	if !filepath.IsAbs(dir) || spec != dir || spec != os.Getenv("OVQ_ADMIN_SPEC") || filepath.Clean(dir) != dir {
		return false
	}
	for _, name := range []string{"package.json", "admin.mjs", "page/index.html"} {
		path := filepath.Join(dir, name)
		real, err := filepath.EvalSymlinks(path)
		if err != nil || real != path {
			return false
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, "package.json"))
	var manifest struct{ Name string }
	if err != nil || json.Unmarshal(b, &manifest) != nil || manifest.Name != "ov-quality" {
		return false
	}
	for _, page := range pluginPages() {
		if page.Spec == spec && page.dir == filepath.Join(dir, "page") && page.file == "index.html" && page.service == nil {
			return true
		}
	}
	return false
}

type ovQualityOutput struct {
	buf    bytes.Buffer
	cancel context.CancelFunc
}

func (o *ovQualityOutput) Write(p []byte) (int, error) {
	if len(p) > (4<<20)-o.buf.Len() {
		o.cancel()
		return 0, io.ErrShortWrite
	}
	return o.buf.Write(p)
}

// Consume each allowed key once, after Token has decoded JSON escapes.
func ovDecodeObject(raw []byte, remaining map[string]any) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok || remaining[key] == nil {
			return false
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil || bytes.Equal(value, []byte("null")) {
			return false
		}
		if json.Unmarshal(value, remaining[key]) != nil {
			return false
		}
		delete(remaining, key)
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return false
	}
	_, err := dec.Token()
	return err == io.EOF
}

var ovSlot = make(chan struct{}, 2)

func ovQuality(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	reject := func(code int) { http.Error(w, "Review unavailable", code) }
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mt != "application/json" || apiFramed(r) || r.Header.Get("Origin") == "null" {
		reject(403)
		return
	}
	var in struct {
		Spec   string
		Params json.RawMessage
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16384))
	envelope := map[string]any{"spec": &in.Spec, "params": &in.Params}
	if err != nil || !ovDecodeObject(body, envelope) || len(envelope) != 0 {
		reject(400)
		return
	}
	var action string
	if !ovDecodeObject(in.Params, map[string]any{
		"action": &action, "ticket": new(string), "text": new(string),
		"page": new(int), "filter": new(string),
	}) {
		reject(400)
		return
	}
	switch action {
	case "snapshot", "approve", "reject", "publish", "reconcile", "purge":
	default:
		reject(400)
		return
	}
	dir, node := appdir.Getenv("OVQ_ADMIN_DIR"), os.Getenv("OVQ_ADMIN_NODE")
	if !filepath.IsAbs(node) || !ovTrusted(in.Spec, dir) {
		reject(403)
		return
	}
	select {
	case ovSlot <- struct{}{}:
		defer func() { <-ovSlot }()
	default:
		reject(429)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	cmd := proc.CommandContext(ctx, node, filepath.Join(dir, "admin.mjs"))
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(in.Params)
	cmd.Env = []string{}
	for _, key := range []string{"SystemRoot", "WINDIR", "OV_QUALITY_OWNER", "OV_QUALITY_STORE_KEY", "OV_QUALITY_DIR", "OV_QUALITY_URL", "OV_QUALITY_API_KEY", "OV_QUALITY_PUBLISH"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.Stderr = io.Discard
	stdout := &ovQualityOutput{cancel: cancel}
	cmd.Stdout = stdout
	err = cmd.Run()
	out := stdout.buf.Bytes()
	if err != nil || !json.Valid(out) || len(out) == 0 || out[0] != '{' {
		reject(502)
		return
	}
	for _, key := range []string{"OV_QUALITY_STORE_KEY", "OV_QUALITY_API_KEY"} {
		if v := os.Getenv(key); v != "" && bytes.Contains(out, []byte(v)) {
			reject(502)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(out)
}
