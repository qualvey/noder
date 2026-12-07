package handler

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"
	"noder/internal/config"
	"noder/internal/db"
	"noder/internal/model"
)

func setupSingboxTest(t *testing.T) chi.Router {
	t.Helper()
	tmpDir, err := os.MkdirTemp("", "noder-singbox-test-*")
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
	r := chi.NewRouter()
	RegisterSingboxReleaseRoutes(r)
	return r
}

func newSingboxUpload(t *testing.T, fileName string, content []byte, fields map[string]string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	fw, err := w.CreateFormFile("file", fileName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatal(err)
	}
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/singbox/releases", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("X-Admin-Token", config.AdminSecretToken)
	return req
}

func TestSingboxReleaseFlow(t *testing.T) {
	r := setupSingboxTest(t)
	content := []byte("MZ fake sing-box exe payload v1")
	sum := sha256.Sum256(content)
	wantSHA := hex.EncodeToString(sum[:])

	// 1. 非 exe 拒绝
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, newSingboxUpload(t, "sing-box.zip", content, map[string]string{"version": "1.12.0"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("non-exe status = %d want 400 body=%s", rec.Code, rec.Body.String())
	}

	// 2. 非 windows/amd64 拒绝
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, newSingboxUpload(t, "sing-box.exe", content, map[string]string{"version": "1.12.0", "arch": "arm64"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("arm64 status = %d want 400 body=%s", rec.Code, rec.Body.String())
	}

	// 3. 正常上传 stable
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, newSingboxUpload(t, "sing-box.exe", content, map[string]string{"version": "1.12.0", "channel": "stable"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("upload status = %d body=%s", rec.Code, rec.Body.String())
	}
	var rel model.SingboxRelease
	if err := json.Unmarshal(rec.Body.Bytes(), &rel); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if rel.SHA256 != wantSHA || rel.Size != int64(len(content)) {
		t.Fatalf("unexpected release: %+v want sha %s", rel, wantSHA)
	}

	// 4. 重复上传 409
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, newSingboxUpload(t, "sing-box.exe", content, map[string]string{"version": "1.12.0", "channel": "stable"}))
	if rec.Code != http.StatusConflict {
		t.Fatalf("dup status = %d want 409 body=%s", rec.Code, rec.Body.String())
	}

	// 5. manifest 公开
	req := httptest.NewRequest(http.MethodGet, "/api/singbox/manifest?arch=amd64&platform=windows&channel=stable", nil)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("manifest status = %d body=%s", rec.Code, rec.Body.String())
	}
	var mf map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &mf); err != nil {
		t.Fatal(err)
	}
	if mf["version"] != "1.12.0" || mf["sha256"] != wantSHA {
		t.Fatalf("manifest mismatch: %s", rec.Body.String())
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("manifest missing ETag")
	}

	// 6. If-None-Match → 304
	req2 := httptest.NewRequest(http.MethodGet, "/api/singbox/manifest?arch=amd64&platform=windows&channel=stable", nil)
	req2.Header.Set("If-None-Match", etag)
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNotModified {
		t.Fatalf("etag status = %d want 304", rec2.Code)
	}

	// 7. beta 通道隔离：stable 存在时 beta 应 404
	reqBeta := httptest.NewRequest(http.MethodGet, "/api/singbox/manifest?arch=amd64&platform=windows&channel=beta", nil)
	recBeta := httptest.NewRecorder()
	r.ServeHTTP(recBeta, reqBeta)
	if recBeta.Code != http.StatusNotFound {
		t.Fatalf("beta status = %d want 404", recBeta.Code)
	}

	// 8. 内核下载
	dlURL := "/dl/kernel/1"
	// 取真实 id
	var rows []model.SingboxRelease
	if err := db.DB.NewSelect().Model(&rows).Scan(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d", len(rows))
	}
	_ = dlURL
	reqDL := httptest.NewRequest(http.MethodGet, "/dl/kernel/"+strconv.FormatInt(rows[0].ID, 10), nil)
	recDL := httptest.NewRecorder()
	r.ServeHTTP(recDL, reqDL)
	if recDL.Code != http.StatusOK {
		t.Fatalf("download status = %d body=%s", recDL.Code, recDL.Body.String())
	}
	if !bytes.Equal(recDL.Body.Bytes(), content) {
		t.Fatal("download content mismatch")
	}
	if ct := recDL.Header().Get("Content-Type"); ct != "application/octet-stream" {
		t.Fatalf("content-type = %q", ct)
	}

	// 9. 停用后 manifest 404 + 下载 404
	reqPut := httptest.NewRequest(http.MethodPut, "/dl/kernel/x", bytes.NewBufferString(`{"is_active":false}`))
	_ = reqPut
}

func TestSingboxReleaseDeactivate(t *testing.T) {
	r := setupSingboxTest(t)
	content := []byte("MZ exe two")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, newSingboxUpload(t, "sing-box.exe", content, map[string]string{"version": "1.13.0", "channel": "beta"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("upload status = %d body=%s", rec.Code, rec.Body.String())
	}
	var rel model.SingboxRelease
	_ = json.Unmarshal(rec.Body.Bytes(), &rel)

	// PUT is_active=false
	putBody, _ := json.Marshal(map[string]any{"is_active": false})
	req := httptest.NewRequest(http.MethodPut, "/api/singbox/releases/"+strconv.FormatInt(rel.ID, 10), bytes.NewReader(putBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Admin-Token", config.AdminSecretToken)
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusOK {
		t.Fatalf("update status = %d body=%s", rec2.Code, rec2.Body.String())
	}

	// manifest 应 404
	reqM := httptest.NewRequest(http.MethodGet, "/api/singbox/manifest?channel=beta", nil)
	recM := httptest.NewRecorder()
	r.ServeHTTP(recM, reqM)
	if recM.Code != http.StatusNotFound {
		t.Fatalf("manifest after deactivate = %d want 404", recM.Code)
	}
	// 下载应 404
	reqD := httptest.NewRequest(http.MethodGet, "/dl/kernel/"+strconv.FormatInt(rel.ID, 10), nil)
	recD := httptest.NewRecorder()
	r.ServeHTTP(recD, reqD)
	if recD.Code != http.StatusNotFound {
		t.Fatalf("download after deactivate = %d want 404", recD.Code)
	}
}
