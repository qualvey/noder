package handler

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	noder "noder"
	"noder/internal/config"
	"noder/internal/db"
	"noder/internal/model"
	"noder/internal/service/file"
)

func setupPackTest(t *testing.T) (chi.Router, []byte) {
	t.Helper()
	tmpDir, err := os.MkdirTemp("", "noder-pack-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmpDir) })
	config.Init(tmpDir)
	database, err := db.InitDB()
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	kernel := []byte("MZ fake sing-box kernel for pack")
	sum := sha256.Sum256(kernel)
	rel := &model.SingboxRelease{
		Version: "2.0.0", Arch: "amd64", Platform: "windows", Channel: "stable",
		StoredName: file.GenerateStoredName("sing-box-2.0.0.exe"),
		SHA256:     hex.EncodeToString(sum[:]),
		Size:       int64(len(kernel)),
		IsActive:   true,
	}
	if err := file.EnsureFilesDir(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(singboxStoredPath(rel.StoredName), kernel, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.NewInsert().Model(rel).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	RegisterSingboxReleaseRoutes(r)
	return r, kernel
}

func readPackEntries(t *testing.T, body []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("pack is not a valid zip: %v", err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(data)
	}
	return out
}

func TestHandleSingPack(t *testing.T) {
	r, kernel := setupPackTest(t)

	req := httptest.NewRequest(http.MethodGet, "/dl/sing-pack?token=my-secret-token&channel=stable", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("pack status = %d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("content-type = %q", ct)
	}
	entries := readPackEntries(t, rec.Body.Bytes())
	for _, want := range []string{"sing-box.exe", "launch.ps1", "start.bat", "config.yaml", "version.json"} {
		if _, ok := entries[want]; !ok {
			t.Fatalf("pack missing entry %q (have %v)", want, packKeys(entries))
		}
	}
	if string(entries["sing-box.exe"]) != string(kernel) {
		t.Fatal("kernel bytes mismatch")
	}
	if !strings.Contains(entries["config.yaml"], "my-secret-token") {
		t.Fatalf("config.yaml missing user token:\n%s", entries["config.yaml"])
	}
	if !strings.Contains(entries["config.yaml"], "/sub") {
		t.Fatalf("config.yaml missing upstream /sub:\n%s", entries["config.yaml"])
	}
	if !strings.Contains(entries["version.json"], `"version":"2.0.0"`) {
		t.Fatalf("version.json mismatch: %s", entries["version.json"])
	}
	for i := 0; i < len(entries["config.yaml"]); i++ {
		if entries["config.yaml"][i] > 0x7F {
			t.Fatalf("config.yaml is not pure ASCII at byte %d; keep its comments in English", i)
		}
	}
	if !strings.Contains(entries["launch.ps1"], "manifest") {
		t.Fatal("launch.ps1 does not look like the slim launcher")
	}
}

func TestHandleSingPackAuth(t *testing.T) {
	r, _ := setupPackTest(t)

	cases := []struct {
		name   string
		target string
		want   int
	}{
		{"no token", "/dl/sing-pack?channel=stable", http.StatusUnauthorized},
		{"bad token", "/dl/sing-pack?token=nope&channel=stable", http.StatusUnauthorized},
		{"bad channel", "/dl/sing-pack?token=my-secret-token&channel=canary", http.StatusBadRequest},
		{"no beta release", "/dl/sing-pack?token=my-secret-token&channel=beta", http.StatusNotFound},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, c.target, nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s: status = %d want %d body=%s", c.name, rec.Code, c.want, rec.Body.String())
		}
	}
}

func TestHandleSingPackDetectsCorruptKernel(t *testing.T) {
	r, _ := setupPackTest(t)
	var rel model.SingboxRelease
	if err := db.DB.NewSelect().Model(&rel).Where("version = ?", "2.0.0").Scan(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Tamper with the on-disk file so its sha no longer matches the DB record
	if err := os.WriteFile(singboxStoredPath(rel.StoredName), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/dl/sing-pack?token=my-secret-token", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d want 500 body=%s", rec.Code, rec.Body.String())
	}
}

func TestPurgeDeprecatedZips(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "noder-purge-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmpDir) })
	config.Init(tmpDir)
	database, err := db.InitDB()
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	if err := file.EnsureFilesDir(); err != nil {
		t.Fatal(err)
	}

	mkDist := func(name, ftype string, content []byte) *model.DistFile {
		d := &model.DistFile{
			Name: name, FileType: ftype, OriginalName: name,
			StoredName: file.GenerateStoredName(name),
			Size:       int64(len(content)), IsActive: true, CreatedAt: "2026-01-01 00:00:00",
		}
		if err := os.WriteFile(filepath.Join(config.FilesDir, d.StoredName), content, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := db.DB.NewInsert().Model(d).Exec(t.Context()); err != nil {
			t.Fatal(err)
		}
		return d
	}
	z1 := mkDist("pack1.zip", "zip", []byte("zipdata1"))
	z2 := mkDist("pack2.zip", "zip", []byte("zipdata2"))
	apk := mkDist("app.apk", "apk", []byte("apkdata"))

	n, freed, err := PurgeDeprecatedZips(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("purged = %d want 2", n)
	}
	if freed != int64(len("zipdata1")+len("zipdata2")) {
		t.Fatalf("freed = %d", freed)
	}
	for _, d := range []*model.DistFile{z1, z2} {
		if _, serr := os.Stat(filepath.Join(config.FilesDir, d.StoredName)); !os.IsNotExist(serr) {
			t.Errorf("zip file still on disk: %s", d.StoredName)
		}
		var got model.DistFile
		if serr := db.DB.NewSelect().Model(&got).Where("id = ?", d.ID).Scan(t.Context()); serr == nil {
			t.Errorf("zip row still in DB: id=%d", d.ID)
		}
	}
	// apk is unaffected
	var kept model.DistFile
	if err := db.DB.NewSelect().Model(&kept).Where("id = ?", apk.ID).Scan(t.Context()); err != nil {
		t.Fatalf("apk row missing: %v", err)
	}
	if _, serr := os.Stat(filepath.Join(config.FilesDir, apk.StoredName)); serr != nil {
		t.Fatalf("apk file missing: %v", serr)
	}

	// Idempotent: second run returns 0
	n2, _, err := PurgeDeprecatedZips(t.Context())
	if err != nil || n2 != 0 {
		t.Fatalf("second purge = %d, %v want 0, nil", n2, err)
	}
}

func TestUploadRejectsZip(t *testing.T) {
	router := setupUploadTest(t)

	// .zip file: 400
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, newUploadRequest(t, "pack.zip", []byte("PK fake"), nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("zip upload status = %d want 400 body=%s", rec.Code, rec.Body.String())
	}

	// Explicit file_type=zip: 400
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, newUploadRequest(t, "note.bin", []byte("hi"), map[string]string{"file_type": "zip"}))
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("explicit zip status = %d want 400 body=%s", rec2.Code, rec2.Body.String())
	}

	// apk upload still works
	rec3 := httptest.NewRecorder()
	router.ServeHTTP(rec3, newUploadRequest(t, "app.apk", []byte("apk"), nil))
	if rec3.Code != http.StatusOK {
		t.Fatalf("apk upload status = %d want 200 body=%s", rec3.Code, rec3.Body.String())
	}
}

func TestEmbeddedLauncherScripts(t *testing.T) {
	// Everything shipped in the slim packs must stay pure ASCII (English comments only): Windows
	// PowerShell 5.1 decodes BOM-less scripts with the system ANSI codepage
	// (e.g. CP936 on zh-CN Windows 10), which mangles non-ASCII bytes and
	// can swallow newlines, breaking parsing (seen on a customer machine:
	// ParserError at 138:10 / 185:1). ASCII decodes identically everywhere.
	// This covers launch.ps1, start.bat, and the per-user rendered configs
	// (config.yaml / config.json), including user-controlled values.
	for name, content := range map[string]string{
		"singbox launch.ps1": noder.SingLauncherPS1,
		"xray launch.ps1":    noder.XrayLauncherPS1,
		"singbox start.bat":  noder.SingLauncherBat,
		"xray start.bat":     noder.XrayLauncherBat,
	} {
		for i := 0; i < len(content); i++ {
			if content[i] > 0x7F {
				t.Fatalf("%s is not pure ASCII at byte %d; keep its comments in English", name, i)
			}
		}
	}
	if !strings.Contains(noder.SingLauncherPS1, "manifest") {
		t.Fatal("embedded launch.ps1 missing kernel manifest logic")
	}
	if !strings.Contains(noder.SingLauncherPS1, "check -c") {
		t.Fatal("embedded launch.ps1 missing check -c gate")
	}
	if !strings.Contains(noder.SingLauncherBat, "launch.ps1") {
		t.Fatal("embedded start.bat missing launcher entry")
	}
}

func packKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
