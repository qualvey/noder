package handler

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

func RegisterFileRoutes(r chi.Router) {
	r.Route("/api/files", func(r chi.Router) {
		r.Use(AdminAuth)
		r.Get("/", ListFiles)
		r.Post("/", UploadFile)
		r.Post("/upload", UploadFile)
		r.Post("/remote", CreateRemoteFile)
		r.Post("/{id}/refresh", RefreshRemoteFile)
		r.Post("/text", CreateTextFile)
		r.Get("/{id}/text", GetTextFileContent)
		r.Put("/{id}/text", UpdateTextFileContent)
		r.Put("/{id}", UpdateFile)
		r.Delete("/{id}", DeleteFile)
	})
}

func ListFiles(w http.ResponseWriter, r *http.Request) {
	var files []*model.DistFile
	if err := db.DB.NewSelect().Model(&files).Order("id DESC").Scan(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if files == nil {
		files = []*model.DistFile{}
	}
	RespondJSON(w, http.StatusOK, files)
}

func UploadFile(w http.ResponseWriter, r *http.Request) {
	// 硬截断：超限直接 413，避免大包占满内存/磁盘后才报错。
	// 预留 10MB 给 multipart 边界与表单字段。
	r.Body = http.MaxBytesReader(w, r.Body, config.MaxFileSize+10<<20)
	// 32MB 常驻内存，其余 spill 到临时文件：100MB 包不再吃满内存。
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		if strings.Contains(err.Error(), "request body too large") {
			RespondError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("文件过大，最大支持 %dMB", config.MaxFileSize/(1024*1024)))
			return
		}
		RespondError(w, http.StatusBadRequest, "Failed to parse form: "+err.Error())
		return
	}

	// 纯文本上传（无 file 部件）：包体小，走原来的内存路径。
	mrFile, header, fileErr := r.FormFile("file")
	if fileErr != nil {
		uploadTextFile(w, r)
		return
	}
	defer mrFile.Close()
	originalName := header.Filename

	if err := file.EnsureFilesDir(); err != nil {
		RespondError(w, http.StatusInternalServerError, "Failed to prepare storage: "+err.Error())
		return
	}

	// 流式落盘 + 边读边算 SHA：内存占用恒定，不再把整个文件读进 RAM。
	tmp, err := os.CreateTemp(config.FilesDir, ".upload-*")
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
	// LimitReader 保证 file 部件本身超限时快速 413（total body 另有 MaxBytesReader 兜底）。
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
		RespondError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("文件过大，最大支持 %dMB", config.MaxFileSize/(1024*1024)))
		return
	}
	sha := hex.EncodeToString(hasher.Sum(nil))

	name := r.FormValue("name")
	if name == "" {
		name = originalName
	}
	fileType := r.FormValue("file_type")
	if fileType == "auto" || fileType == "" {
		fileType = file.DetectFileType(originalName)
	}
	remark := r.FormValue("remark")
	templateName := r.FormValue("template_name")
	downloadName := r.FormValue("download_name")
	forceStr := r.FormValue("force")
	force := forceStr == "true" || forceStr == "1"

	if fileType == "zip" {
		// 直接在临时文件上校验 ZIP：不再全量加载到内存。
		zr, err := zip.OpenReader(tmpName)
		if err != nil {
			RespondError(w, http.StatusBadRequest, "无效的 ZIP 文件")
			return
		}
		var names []string
		for _, f := range zr.File {
			names = append(names, f.Name)
		}
		_ = zr.Close()
		if templateName == "" {
			for _, n := range names {
				lower := strings.ToLower(n)
				if strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml") || strings.HasSuffix(lower, ".json") {
					templateName = n
					break
				}
			}
			if templateName == "" {
				RespondError(w, http.StatusBadRequest, "ZIP 内未找到 .yaml/.yml 模板，请指定模板文件名")
				return
			}
		} else {
			matched := false
			baseTpl := filepath.Base(templateName)
			for _, n := range names {
				if filepath.Base(n) == baseTpl || n == templateName {
					matched = true
					break
				}
			}
			if !matched {
				RespondError(w, http.StatusBadRequest, fmt.Sprintf("ZIP 中不存在模板文件: %s", templateName))
				return
			}
		}
	}

	// 重复检查：流式比对历史同名文件的哈希，不再全量读入内存。
	var existing []*model.DistFile
	_ = db.DB.NewSelect().Model(&existing).Where("original_name = ?", originalName).Scan(r.Context())

	var dup *model.DistFile
	for _, ef := range existing {
		if h, err := file.HashStoredFile(ef); err == nil && h == sha {
			dup = ef
			break
		}
	}

	if dup != nil {
		if !force {
			RespondError(w, http.StatusConflict, "文件已存在 (SHA-256 相同)，如需覆盖请开启强制上传")
			return
		}
		// 覆盖现有文件
		dup.Size = size
		dup.Name = name
		if templateName != "" {
			dup.TemplateName = &templateName
		}
		if downloadName != "" {
			dup.DownloadName = &downloadName
		}
		if remark != "" {
			dup.Remark = &remark
		}
		if err := file.ReplaceStoredFile(dup, tmpName); err != nil {
			RespondError(w, http.StatusInternalServerError, "Failed to write file: "+err.Error())
			return
		}
		consumed = true
		_, _ = db.DB.NewUpdate().Model(dup).Where("id = ?", dup.ID).Exec(r.Context())
		RespondJSON(w, http.StatusOK, dup)
		return
	}

	dist := &model.DistFile{
		Name:         name,
		FileType:     fileType,
		OriginalName: originalName,
		StoredName:   file.GenerateStoredName(originalName),
		Size:         size,
		IsActive:     true,
		CreatedAt:    time.Now().Format("2006-01-02 15:04:05"),
	}
	if templateName != "" {
		dist.TemplateName = &templateName
	}
	if downloadName != "" {
		dist.DownloadName = &downloadName
	}
	if remark != "" {
		dist.Remark = &remark
	}

	// 先落盘再入库：入库失败时删除孤儿文件，避免 DB 里残留无效记录。
	if err := file.ReplaceStoredFile(dist, tmpName); err != nil {
		RespondError(w, http.StatusInternalServerError, "Failed to write file: "+err.Error())
		return
	}
	consumed = true

	if _, err := db.DB.NewInsert().Model(dist).Exec(r.Context()); err != nil {
		_ = os.Remove(file.StoredFilePath(dist))
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	RespondJSON(w, http.StatusOK, dist)
}

// uploadTextFile 处理纯文本上传（无 file 部件，包体小，走内存路径）。
func uploadTextFile(w http.ResponseWriter, r *http.Request) {
	text := r.FormValue("content_text")
	if text == "" {
		RespondError(w, http.StatusBadRequest, "Missing 'file' or 'content_text' field")
		return
	}
	content := []byte(text)
	fileType := "text"
	originalName := r.FormValue("name")
	if originalName == "" {
		originalName = "text.txt"
	} else if filepath.Ext(originalName) == "" {
		originalName += ".txt"
	}

	name := r.FormValue("name")
	if name == "" {
		name = originalName
	}
	remark := r.FormValue("remark")
	downloadName := r.FormValue("download_name")
	forceStr := r.FormValue("force")
	force := forceStr == "true" || forceStr == "1"

	sha := file.ComputeSHA256(content)

	// 重复检查
	var existing []*model.DistFile
	_ = db.DB.NewSelect().Model(&existing).Where("original_name = ?", originalName).Scan(r.Context())

	var dup *model.DistFile
	for _, ef := range existing {
		if h, err := file.HashStoredFile(ef); err == nil && h == sha {
			dup = ef
			break
		}
	}

	if dup != nil {
		if !force {
			RespondError(w, http.StatusConflict, "文件已存在 (SHA-256 相同)，如需覆盖请开启强制上传")
			return
		}
		// 覆盖现有文件
		dup.Size = int64(len(content))
		dup.Name = name
		if downloadName != "" {
			dup.DownloadName = &downloadName
		}
		if remark != "" {
			dup.Remark = &remark
		}
		_ = file.SaveFileContent(dup, content)
		_, _ = db.DB.NewUpdate().Model(dup).Where("id = ?", dup.ID).Exec(r.Context())
		RespondJSON(w, http.StatusOK, dup)
		return
	}

	dist := &model.DistFile{
		Name:         name,
		FileType:     fileType,
		OriginalName: originalName,
		StoredName:   file.GenerateStoredName(originalName),
		Size:         int64(len(content)),
		IsActive:     true,
		CreatedAt:    time.Now().Format("2006-01-02 15:04:05"),
	}
	if downloadName != "" {
		dist.DownloadName = &downloadName
	}
	if remark != "" {
		dist.Remark = &remark
	}

	if _, err := db.DB.NewInsert().Model(dist).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if err := file.SaveFileContent(dist, content); err != nil {
		RespondError(w, http.StatusInternalServerError, "Failed to write file: "+err.Error())
		return
	}

	RespondJSON(w, http.StatusOK, dist)
}

func CreateRemoteFile(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL          string  `json:"url"`
		Name         *string `json:"name"`
		Remark       *string `json:"remark"`
		DownloadName *string `json:"download_name"`
		FileType     *string `json:"file_type"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}

	if body.URL == "" {
		RespondError(w, http.StatusBadRequest, "Missing url")
		return
	}

	content, err := file.FetchRemoteFile(body.URL)
	if err != nil {
		HandleAPIError(w, err)
		return
	}

	origName := file.ExtractFileNameFromURL(body.URL)
	ft := file.DetectFileType(origName)
	if body.FileType != nil && *body.FileType != "" {
		ft = *body.FileType
	}
	name := origName
	if body.Name != nil && *body.Name != "" {
		name = *body.Name
	}

	cachedAt := time.Now().Format("2006-01-02 15:04:05")
	dist := &model.DistFile{
		Name:         name,
		FileType:     ft,
		OriginalName: origName,
		StoredName:   file.GenerateStoredName(origName),
		Size:         int64(len(content)),
		IsActive:     true,
		SourceURL:    &body.URL,
		CachedAt:     &cachedAt,
		Remark:       body.Remark,
		DownloadName: body.DownloadName,
		CreatedAt:    cachedAt,
	}

	if _, err := db.DB.NewInsert().Model(dist).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	_ = file.SaveFileContent(dist, content)
	RespondJSON(w, http.StatusOK, dist)
}

func RefreshRemoteFile(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, _ := strconv.ParseInt(idStr, 10, 64)

	var dist model.DistFile
	if err := db.DB.NewSelect().Model(&dist).Where("id = ?", id).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "File not found")
		return
	}

	if dist.SourceURL == nil || *dist.SourceURL == "" {
		RespondError(w, http.StatusBadRequest, "非远程文件无法刷新缓存")
		return
	}

	content, err := file.FetchRemoteFile(*dist.SourceURL)
	if err != nil {
		HandleAPIError(w, err)
		return
	}

	dist.Size = int64(len(content))
	cachedAt := time.Now().Format("2006-01-02 15:04:05")
	dist.CachedAt = &cachedAt

	_ = file.SaveFileContent(&dist, content)
	_, _ = db.DB.NewUpdate().Model(&dist).Where("id = ?", id).Exec(r.Context())

	RespondJSON(w, http.StatusOK, dist)
}

func CreateTextFile(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name         string  `json:"name"`
		Content      string  `json:"content"`
		Remark       *string `json:"remark"`
		DownloadName *string `json:"download_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}

	if body.Name == "" {
		RespondError(w, http.StatusBadRequest, "Name is required")
		return
	}

	contentBytes := []byte(body.Content)
	origName := body.Name
	if filepath.Ext(origName) == "" {
		origName += ".txt"
	}

	dist := &model.DistFile{
		Name:         body.Name,
		FileType:     "text",
		OriginalName: origName,
		StoredName:   file.GenerateStoredName(origName),
		Size:         int64(len(contentBytes)),
		IsActive:     true,
		Remark:       body.Remark,
		DownloadName: body.DownloadName,
		CreatedAt:    time.Now().Format("2006-01-02 15:04:05"),
	}

	if _, err := db.DB.NewInsert().Model(dist).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	_ = file.SaveFileContent(dist, contentBytes)
	RespondJSON(w, http.StatusOK, dist)
}

func GetTextFileContent(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, _ := strconv.ParseInt(idStr, 10, 64)

	var dist model.DistFile
	if err := db.DB.NewSelect().Model(&dist).Where("id = ?", id).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "File not found")
		return
	}

	if dist.FileType != "text" {
		RespondError(w, http.StatusBadRequest, "非文本文件无法以文本形式查看")
		return
	}

	data, err := file.ReadFileContent(&dist)
	if err != nil {
		RespondError(w, http.StatusInternalServerError, "Failed to read text file: "+err.Error())
		return
	}

	RespondJSON(w, http.StatusOK, map[string]string{"content": string(data)})
}

func UpdateTextFileContent(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, _ := strconv.ParseInt(idStr, 10, 64)

	var dist model.DistFile
	if err := db.DB.NewSelect().Model(&dist).Where("id = ?", id).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "File not found")
		return
	}

	if dist.FileType != "text" {
		RespondError(w, http.StatusBadRequest, "非文本文件无法直接编辑内容")
		return
	}

	var body struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}

	contentBytes := []byte(body.Content)
	dist.Size = int64(len(contentBytes))
	_ = file.SaveFileContent(&dist, contentBytes)
	_, _ = db.DB.NewUpdate().Model(&dist).Where("id = ?", id).Exec(r.Context())

	RespondJSON(w, http.StatusOK, dist)
}

func UpdateFile(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, _ := strconv.ParseInt(idStr, 10, 64)

	var dist model.DistFile
	if err := db.DB.NewSelect().Model(&dist).Where("id = ?", id).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "File not found")
		return
	}

	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}

	if name, ok := body["name"].(string); ok {
		dist.Name = name
	}
	if active, ok := body["is_active"].(bool); ok {
		dist.IsActive = active
	}
	if rem, ok := body["remark"].(string); ok {
		dist.Remark = &rem
	}
	if dlName, ok := body["download_name"].(string); ok {
		dist.DownloadName = &dlName
	}
	if tplName, ok := body["template_name"].(string); ok {
		dist.TemplateName = &tplName
	}

	_, _ = db.DB.NewUpdate().Model(&dist).Where("id = ?", id).Exec(r.Context())
	RespondJSON(w, http.StatusOK, dist)
}

func DeleteFile(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, _ := strconv.ParseInt(idStr, 10, 64)

	var dist model.DistFile
	if err := db.DB.NewSelect().Model(&dist).Where("id = ?", id).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "File not found")
		return
	}

	_ = file.DeleteStoredFile(&dist)
	_, _ = db.DB.NewDelete().Model(&dist).Where("id = ?", id).Exec(r.Context())

	RespondJSON(w, http.StatusOK, map[string]string{"message": "File deleted"})
}
