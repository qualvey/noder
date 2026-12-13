package handler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"noder/internal/config"
	"noder/internal/db"
	"noder/internal/model"
	"noder/internal/service/file"
)

// RegisterXrayReleaseRoutes standalone xray kernel channel (mirrors singbox, separate table):
//   - Admin: /api/xray/releases CRUD (manually upload xray.exe)
//   - Public: /api/xray/manifest (ETag/sha256 + 304) + /dl/xray-kernel/{id} (anonymous download)
func RegisterXrayReleaseRoutes(r chi.Router) {
	r.Route("/api/xray", func(r chi.Router) {
		r.Get("/manifest", GetXrayManifest)
		r.Group(func(r chi.Router) {
			r.Use(AdminAuth)
			r.Get("/releases", ListXrayReleases)
			r.Post("/releases", UploadXrayRelease)
			r.Put("/releases/{id}", UpdateXrayRelease)
			r.Delete("/releases/{id}", DeleteXrayRelease)
		})
	})
	r.Get("/dl/xray-kernel/{id}", DownloadXrayKernel)
	// Slim pack: kernel + launcher + per-user rendered config.json, user token auth
	r.Get("/dl/xray-pack", HandleXrayPack)
}

func xrayStoredPath(storedName string) string {
	return filepath.Join(config.FilesDir, storedName)
}

func normalizeXrayChannel(c string) string {
	c = strings.ToLower(strings.TrimSpace(c))
	if c == "" {
		return "stable"
	}
	return c
}

func ListXrayReleases(w http.ResponseWriter, r *http.Request) {
	var rows []model.XrayRelease
	if err := db.DB.NewSelect().Model(&rows).Order("id DESC").Scan(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if rows == nil {
		rows = []model.XrayRelease{}
	}
	RespondJSON(w, http.StatusOK, rows)
}

// UploadXrayRelease manual upload only (user provides xray.exe).
// multipart: file(*.exe) + version + channel(stable|beta) + remark? + force?
func UploadXrayRelease(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, config.MaxFileSize+10<<20)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		if strings.Contains(err.Error(), "request body too large") {
			RespondError(w, http.StatusRequestEntityTooLarge, "文件过大")
			return
		}
		RespondError(w, http.StatusBadRequest, "Failed to parse form: "+err.Error())
		return
	}
	mrFile, header, err := r.FormFile("file")
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Missing 'file' field")
		return
	}
	defer mrFile.Close()

	arch := strings.TrimSpace(r.FormValue("arch"))
	if arch == "" {
		arch = "amd64"
	}
	platform := strings.TrimSpace(r.FormValue("platform"))
	if platform == "" {
		platform = "windows"
	}
	channel := normalizeXrayChannel(r.FormValue("channel"))
	if arch != "amd64" || platform != "windows" {
		RespondError(w, http.StatusBadRequest, "首版仅支持 windows/amd64")
		return
	}
	if channel != "stable" && channel != "beta" {
		RespondError(w, http.StatusBadRequest, "channel must be stable or beta")
		return
	}
	version := strings.TrimSpace(r.FormValue("version"))
	if version == "" {
		base := strings.TrimSuffix(header.Filename, filepath.Ext(header.Filename))
		lower := strings.ToLower(base)
		lower = strings.TrimPrefix(lower, "xray-")
		lower = strings.TrimPrefix(lower, "xray_")
		lower = strings.TrimPrefix(lower, "v")
		version = strings.TrimSpace(lower)
	}
	if version == "" || len(version) > 64 || strings.ContainsAny(version, "\r\n\"'") {
		RespondError(w, http.StatusBadRequest, "version is required (e.g. 1.8.0)")
		return
	}
	originalName := header.Filename
	if !strings.HasSuffix(strings.ToLower(originalName), ".exe") {
		RespondError(w, http.StatusBadRequest, "仅支持 .exe 内核文件")
		return
	}
	remark := strings.TrimSpace(r.FormValue("remark"))
	force := r.FormValue("force") == "true" || r.FormValue("force") == "1"

	if err := file.EnsureFilesDir(); err != nil {
		RespondError(w, http.StatusInternalServerError, "Failed to prepare storage: "+err.Error())
		return
	}

	tmp, err := os.CreateTemp(config.FilesDir, ".xray-upload-*")
	if err != nil {
		RespondError(w, http.StatusInternalServerError, "Failed to create temp file: "+err.Error())
		return
	}
	tmpName := tmp.Name()
	consumed := false
	defer func() {
		if !consumed {
			_ = os.Remove(tmpName)
		}
	}()
	hasher := sha256.New()
	size, err := io.Copy(tmp, io.TeeReader(io.LimitReader(mrFile, config.MaxFileSize+1), hasher))
	if err != nil {
		_ = tmp.Close()
		RespondError(w, http.StatusInternalServerError, "Failed to read file: "+err.Error())
		return
	}
	if err := tmp.Close(); err != nil {
		RespondError(w, http.StatusInternalServerError, "Failed to persist file: "+err.Error())
		return
	}
	if size > config.MaxFileSize {
		RespondError(w, http.StatusRequestEntityTooLarge, "文件过大")
		return
	}
	if size == 0 {
		RespondError(w, http.StatusBadRequest, "空文件拒绝入库")
		return
	}
	sha := hex.EncodeToString(hasher.Sum(nil))

	var existing model.XrayRelease
	found := false
	if err := db.DB.NewSelect().Model(&existing).
		Where("version = ? AND arch = ? AND platform = ? AND channel = ?", version, arch, platform, channel).
		Scan(r.Context()); err == nil && existing.ID != 0 {
		found = true
	}
	if found {
		if !force {
			RespondError(w, http.StatusConflict, "该版本已存在，如需覆盖请开启强制上传")
			return
		}
		dst := xrayStoredPath(existing.StoredName)
		if err := os.Rename(tmpName, dst); err != nil {
			in, oerr := os.Open(tmpName)
			if oerr != nil {
				RespondError(w, http.StatusInternalServerError, "Failed to write file: "+oerr.Error())
				return
			}
			defer in.Close()
			out, oerr := os.Create(dst)
			if oerr != nil {
				RespondError(w, http.StatusInternalServerError, "Failed to write file: "+oerr.Error())
				return
			}
			_, cpyErr := io.Copy(out, in)
			syncErr := out.Sync()
			closeErr := out.Close()
			if cpyErr != nil || syncErr != nil || closeErr != nil {
				RespondError(w, http.StatusInternalServerError, "Failed to write file")
				return
			}
			_ = os.Remove(tmpName)
		}
		consumed = true
		existing.SHA256 = sha
		existing.Size = size
		existing.IsActive = true
		existing.UpdatedAt = time.Now()
		if remark != "" {
			existing.Remark = &remark
		}
		if _, err := db.DB.NewUpdate().Model(&existing).Where("id = ?", existing.ID).Exec(r.Context()); err != nil {
			RespondError(w, http.StatusInternalServerError, err.Error())
			return
		}
		RespondJSON(w, http.StatusOK, existing)
		return
	}

	storedName := file.GenerateStoredName("xray-"+version+"-windows-amd64.exe")
	dst := xrayStoredPath(storedName)
	if err := os.Rename(tmpName, dst); err != nil {
		in, oerr := os.Open(tmpName)
		if oerr != nil {
			RespondError(w, http.StatusInternalServerError, "Failed to write file: "+oerr.Error())
			return
		}
		defer in.Close()
		out, oerr := os.Create(dst)
		if oerr != nil {
			RespondError(w, http.StatusInternalServerError, "Failed to write file: "+oerr.Error())
			return
		}
		_, cpyErr := io.Copy(out, in)
		syncErr := out.Sync()
		closeErr := out.Close()
		if cpyErr != nil || syncErr != nil || closeErr != nil {
			RespondError(w, http.StatusInternalServerError, "Failed to write file")
			return
		}
		_ = os.Remove(tmpName)
	}
	consumed = true

	rel := &model.XrayRelease{
		Version: version, Arch: arch, Platform: platform, Channel: channel,
		StoredName: storedName, SHA256: sha, Size: size,
		IsActive: true, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if remark != "" {
		rel.Remark = &remark
	}
	if _, err := db.DB.NewInsert().Model(rel).Exec(r.Context()); err != nil {
		_ = os.Remove(dst)
		if strings.Contains(err.Error(), "UNIQUE") || strings.Contains(err.Error(), "unique") {
			RespondError(w, http.StatusConflict, "该版本已存在，如需覆盖请开启强制上传")
			return
		}
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	RespondJSON(w, http.StatusOK, rel)
}

func UpdateXrayRelease(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid id")
		return
	}
	var rel model.XrayRelease
	if err := db.DB.NewSelect().Model(&rel).Where("id = ?", id).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "Release not found")
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	if v, ok := body["is_active"].(bool); ok {
		rel.IsActive = v
	}
	if v, ok := body["remark"].(string); ok {
		if strings.TrimSpace(v) == "" {
			rel.Remark = nil
		} else {
			rel.Remark = &v
		}
	}
	if v, ok := body["channel"].(string); ok {
		c := normalizeXrayChannel(v)
		if c != "stable" && c != "beta" {
			RespondError(w, http.StatusBadRequest, "channel must be stable or beta")
			return
		}
		rel.Channel = c
	}
	rel.UpdatedAt = time.Now()
	if _, err := db.DB.NewUpdate().Model(&rel).Where("id = ?", id).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	RespondJSON(w, http.StatusOK, rel)
}

func DeleteXrayRelease(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid id")
		return
	}
	var rel model.XrayRelease
	if err := db.DB.NewSelect().Model(&rel).Where("id = ?", id).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "Release not found")
		return
	}
	_ = os.Remove(xrayStoredPath(rel.StoredName))
	_, _ = db.DB.NewDelete().Model(&rel).Where("id = ?", id).Exec(r.Context())
	RespondJSON(w, http.StatusOK, map[string]string{"message": "deleted"})
}

// GetXrayManifest public anonymous (CDN friendly):
// GET /api/xray/manifest?arch=amd64&platform=windows&channel=stable
func GetXrayManifest(w http.ResponseWriter, r *http.Request) {
	arch := strings.TrimSpace(r.URL.Query().Get("arch"))
	if arch == "" {
		arch = "amd64"
	}
	platform := strings.TrimSpace(r.URL.Query().Get("platform"))
	if platform == "" {
		platform = "windows"
	}
	channel := normalizeXrayChannel(r.URL.Query().Get("channel"))
	if arch != "amd64" || platform != "windows" {
		RespondError(w, http.StatusBadRequest, "首版仅支持 windows/amd64")
		return
	}
	if channel != "stable" && channel != "beta" {
		RespondError(w, http.StatusBadRequest, "channel must be stable or beta")
		return
	}
	var rel model.XrayRelease
	if err := db.DB.NewSelect().Model(&rel).
		Where("arch = ? AND platform = ? AND channel = ? AND is_active = ?", arch, platform, channel, true).
		Order("id DESC").Limit(1).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "no active release for this channel")
		return
	}
	w.Header().Set("ETag", `"`+rel.SHA256+`"`)
	w.Header().Set("Cache-Control", "public, max-age=60")
	if r.Header.Get("If-None-Match") == `"`+rel.SHA256+`"` || r.Header.Get("If-None-Match") == rel.SHA256 {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	RespondJSON(w, http.StatusOK, map[string]any{
		"version":      rel.Version,
		"arch":         rel.Arch,
		"platform":     rel.Platform,
		"channel":      rel.Channel,
		"sha256":       rel.SHA256,
		"size":         rel.Size,
		"download_url": "/dl/xray-kernel/" + strconv.FormatInt(rel.ID, 10),
	})
}

// DownloadXrayKernel public anonymous download: only is_active=1 is downloadable.
func DownloadXrayKernel(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid id")
		return
	}
	var rel model.XrayRelease
	if err := db.DB.NewSelect().Model(&rel).Where("id = ?", id).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "kernel not found")
		return
	}
	if !rel.IsActive {
		RespondError(w, http.StatusNotFound, "kernel is inactive")
		return
	}
	path := xrayStoredPath(rel.StoredName)
	f, err := os.Open(path)
	if err != nil {
		RespondError(w, http.StatusInternalServerError, "failed to read kernel: "+err.Error())
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		RespondError(w, http.StatusInternalServerError, "failed to stat kernel")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	w.Header().Set("ETag", `"`+rel.SHA256+`"`)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	fname := "xray-" + rel.Version + "-windows-amd64.exe"
	w.Header().Set("Content-Disposition", `attachment; filename="`+fname+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}
