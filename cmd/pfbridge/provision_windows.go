package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/yetone/magpie/internal/proc"
)

const modelURL = "https://huggingface.co/LocalAI-io/privacy-filter-GGUF/resolve/935d86882f4b5dc6e0eef05aae48ae5ba0a82a7a/privacy-filter-q8.gguf"
const helperURL = "https://github.com/yetone/magpie/releases/download/pf-v5/pf-serve-windows-amd64.zip"
const helperSHA = "ef346232d356107fbe6e612e92d6f09717b7d8c267081c9ec29f2a9d47566e10"

func atomicAsset(dst string, src io.Reader, limit int64, hash string) error {
	f, e := os.CreateTemp(filepath.Dir(dst), ".pf-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	n, e := io.Copy(f, io.LimitReader(src, limit+1))
	end := f.Close()
	if e != nil {
		return e
	}
	if end != nil {
		return end
	}
	if n > limit || (hash != "" && !checked(f.Name(), hash)) {
		return fmt.Errorf("invalid asset %s", filepath.Base(dst))
	}
	return os.Rename(f.Name(), dst)
}
func saveAsset(dst string, b []byte) error {
	return atomicAsset(dst, bytes.NewReader(b), int64(len(b)), "")
}
func renew(dir string) error { return bridgeTLS(dir, time.Now(), false) }
func bridgeTLS(dir string, now time.Time, install bool) error {
	client := filepath.Join(dir, "client")
	if e := os.MkdirAll(client, 0700); e != nil {
		return e
	}
	fresh := true
	for _, isHost := range []bool{true, false} {
		path := client
		if isHost {
			path = dir
		}
		cfg, e := credentials(path, isHost)
		if e != nil {
			fresh = false
			break
		}
		cert, e := x509.ParseCertificate(cfg.Certificates[0].Certificate[0])
		if e != nil || cert.NotBefore.After(now) || cert.NotAfter.Before(now.Add(30*24*time.Hour)) {
			fresh = false
			break
		}
	}
	for _, name := range []string{"server.crt", "client.crt"} {
		a, e := os.ReadFile(filepath.Join(dir, name))
		b, f := os.ReadFile(filepath.Join(client, name))
		if e != nil || f != nil || !bytes.Equal(a, b) {
			fresh = false
		}
	}
	if fresh {
		return nil
	}
	if !install {
		if _, e := os.Stat(filepath.Join(dir, "server.key")); e != nil {
			return e
		}
	}
	for _, name := range []string{"client", "server"} {
		pub, key, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			return e
		}
		serial, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 126))
		if e != nil {
			return e
		}
		t := &x509.Certificate{SerialNumber: serial, NotBefore: now.Add(-10 * time.Minute), NotAfter: now.Add(365 * 24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
		owner := client
		if name == "server" {
			owner = dir
			t.DNSNames = []string{"host.docker.internal"}
			t.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		}
		der, e := x509.CreateCertificate(rand.Reader, t, t, pub, key)
		if e != nil {
			return e
		}
		priv, e := x509.MarshalPKCS8PrivateKey(key)
		if e != nil {
			return e
		}
		if e = saveAsset(filepath.Join(owner, name+".key"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: priv})); e != nil {
			return e
		}
		for _, base := range []string{dir, client} {
			if e = saveAsset(filepath.Join(base, name+".crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})); e != nil {
				return e
			}
		}
	}
	return nil
}
func downloadAsset(url, dst, hash string, limit int64) error {
	client := http.Client{Timeout: 45 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || len(via) > 8 {
			return errors.New("invalid redirect")
		}
		return nil
	}}
	resp, e := client.Get(url)
	if e != nil {
		return fmt.Errorf("download failed for %s, check HTTPS_PROXY", filepath.Base(dst))
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("asset HTTP %d", resp.StatusCode)
	}
	return atomicAsset(dst, resp.Body, limit, hash)
}
func copyAsset(from, dst, hash string, limit int64) error {
	f, e := os.Open(from)
	if e != nil {
		return e
	}
	defer f.Close()
	return atomicAsset(dst, f, limit, hash)
}
func copyCached(dir, dst string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	tmp, e := os.CreateTemp(dir, ".pf-*")
	if e != nil {
		return false
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	cmd := proc.CommandContext(ctx, "docker", "cp", "magpie:/config/cache/magpie/privacy-filter/privacy-filter-q8-"+modelHash[:12]+".gguf", tmp.Name())
	hideChild(cmd)
	return cmd.Run() == nil && checked(tmp.Name(), modelHash) && os.Rename(tmp.Name(), dst) == nil
}
func extractVulkan(dir, dst string) error {
	z := filepath.Join(dir, ".pf-v5.zip")
	if e := downloadAsset(helperURL, z, helperSHA, 128<<20); e != nil {
		return e
	}
	defer os.Remove(z)
	archive, e := zip.OpenReader(z)
	if e != nil {
		return e
	}
	defer archive.Close()
	f, e := archive.Open("pf-serve-vulkan.exe")
	if e != nil {
		return e
	}
	defer f.Close()
	return atomicAsset(dst, f, 128<<20, exeHash)
}
func provision(dir string) error {
	if !bytes.HasPrefix(clientPayload, []byte("\x7fELF")) {
		return errors.New("missing embedded Linux client, build with package.ps1")
	}
	for _, sub := range []string{"win", "client"} {
		if e := os.MkdirAll(filepath.Join(dir, sub), 0700); e != nil {
			return e
		}
	}
	assets := os.Getenv("PFBRIDGE_ASSETS")
	model := filepath.Join(dir, "model.gguf")
	exe := filepath.Join(dir, "win", "pf-serve-vulkan.exe")
	if !checked(model, modelHash) {
		if assets != "" {
			if e := copyAsset(filepath.Join(assets, "model.gguf"), model, modelHash, 1637572192); e != nil {
				return e
			}
		} else if !copyCached(dir, model) {
			if e := downloadAsset(modelURL, model, modelHash, 1637572192); e != nil {
				return e
			}
		}
	}
	if !checked(exe, exeHash) {
		if assets != "" {
			if e := copyAsset(filepath.Join(assets, "win", "pf-serve-vulkan.exe"), exe, exeHash, 128<<20); e != nil {
				return e
			}
		} else if e := extractVulkan(dir, exe); e != nil {
			return e
		}
	}
	if e := saveAsset(filepath.Join(dir, "client", "pf-serve-vulkan"), clientPayload); e != nil {
		return e
	}
	return bridgeTLS(dir, time.Now(), true)
}
