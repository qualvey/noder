package handler

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"
	"noder/internal/config"
	"noder/internal/db"
	"noder/internal/model"
)

// newUploadRequest 构造 multipart 上传请求：file 部件可选，其余为普通字段。
func newUploadRequest(t *testing.T, fileName string, fileContent []byte, fields map[string]string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if fileName != "" {
		fw, err := w.CreateFormFile("file", fileName)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(fileContent); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/files", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return req
}

func setupUploadTest(t *testing.T) chi.Router {
	t.Helper()
	tmpDir, err := os.MkdirTemp("", "noder-upload-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmpDir) })

	origMax := config.MaxFileSize
	t.Cleanup(func() { config.MaxFileSize = origMax })

	config.Init(tmpDir)
	database, err := db.InitDB()
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	router := chi.NewRouter()
	router.Post("/api/files", UploadFile)
	return router
}

func decodeDistFile(t *testing.T, rec *httptest.ResponseRecorder) *model.DistFile {
	t.Helper()
	var dist model.DistFile
	if err := json.Unmarshal(rec.Body.Bytes(), &dist); err != nil {
		t.Fatalf("decode response failed: %v body=%q", err, rec.Body.String())
	}
	return &dist
}

func TestUploadFileStreamsToDisk(t *testing.T) {
	router := setupUploadTest(t)

	content := []byte("fake apk payload 12345")
	req := newUploadRequest(t, "app.apk", content, map[string]string{"remark": "test"})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	dist := decodeDistFile(t, rec)
	if dist.Size != int64(len(content)) {
		t.Fatalf("size = %d, want %d", dist.Size, len(content))
	}
	if dist.FileType != "apk" {
		t.Fatalf("file_type = %q, want apk", dist.FileType)
	}
	onDisk, err := os.ReadFile(filepath.Join(config.FilesDir, dist.StoredName))
	if err != nil {
		t.Fatalf("stored file missing: %v", err)
	}
	if !bytes.Equal(onDisk, content) {
		t.Fatal("stored content mismatch")
	}

	// 同内容再次上传：409 去重
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, newUploadRequest(t, "app.apk", content, nil))
	if rec2.Code != http.StatusConflict {
		t.Fatalf("dup status = %d, want 409 body=%s", rec2.Code, rec2.Body.String())
	}

	// force=true 覆盖：200
	rec3 := httptest.NewRecorder()
	router.ServeHTTP(rec3, newUploadRequest(t, "app.apk", content, map[string]string{"force": "true"}))
	if rec3.Code != http.StatusOK {
		t.Fatalf("force status = %d, body = %s", rec3.Code, rec3.Body.String())
	}
}

func TestUploadFileRejectsOversize(t *testing.T) {
	router := setupUploadTest(t)
	config.MaxFileSize = 10 // 10 字节上限

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, newUploadRequest(t, "big.apk", bytes.Repeat([]byte("x"), 1024), nil))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413 body=%s", rec.Code, rec.Body.String())
	}
}

func TestUploadFileZipValidation(t *testing.T) {
	router := setupUploadTest(t)

	// 无模板的 zip → 400
	var bad bytes.Buffer
	zw := zip.NewWriter(&bad)
	fw, _ := zw.Create("readme.txt")
	_, _ = fw.Write([]byte("hi"))
	_ = zw.Close()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, newUploadRequest(t, "pack.zip", bad.Bytes(), nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad zip status = %d, want 400 body=%s", rec.Code, rec.Body.String())
	}

	// 含 yaml 的 zip → 200
	var good bytes.Buffer
	zw2 := zip.NewWriter(&good)
	fw2, _ := zw2.Create("config.yaml")
	_, _ = fw2.Write([]byte("proxies: []"))
	_ = zw2.Close()
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, newUploadRequest(t, "pack.zip", good.Bytes(), nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("good zip status = %d, body=%s", rec2.Code, rec2.Body.String())
	}
	if got := decodeDistFile(t, rec2); got.FileType != "zip" {
		t.Fatalf("file_type = %q, want zip", got.FileType)
	}
}

func TestUploadTextFile(t *testing.T) {
	router := setupUploadTest(t)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, newUploadRequest(t, "", nil, map[string]string{
		"content_text": "hello text",
		"name":         "note",
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	dist := decodeDistFile(t, rec)
	if dist.FileType != "text" || dist.Size != int64(len("hello text")) {
		t.Fatalf("unexpected dist: %+v", dist)
	}
}
