package handler

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"strings"

	"noder"
	"noder/internal/db"
	"noder/internal/model"
)

// Slim pack: xray kernel + launcher scripts + per-user rendered config.json, zipped for external download.

// HandleXrayPack builds a per-user slim pack:
// GET /dl/xray-pack?token={user_token|sub_tok_*}&channel=stable|beta
func HandleXrayPack(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token == "" {
		RespondError(w, http.StatusUnauthorized, "缺少鉴权 Token (请使用 ?token=xxx)")
		return
	}
	_, err := getActiveUser(r.Context(), token)
	if err != nil {
		HandleAPIError(w, err)
		return
	}
	channel := normalizeXrayChannel(r.URL.Query().Get("channel"))
	if channel != "stable" && channel != "beta" {
		RespondError(w, http.StatusBadRequest, "channel must be stable or beta")
		return
	}

	var rel model.XrayRelease
	if err := db.DB.NewSelect().Model(&rel).
		Where("arch = ? AND platform = ? AND channel = ? AND is_active = ?", "amd64", "windows", channel, true).
		Order("id DESC").Limit(1).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "该通道暂无可用内核，请先在内核管理上传")
		return
	}

	kernel, err := os.ReadFile(xrayStoredPath(rel.StoredName))
	if err != nil || len(kernel) == 0 {
		RespondError(w, http.StatusInternalServerError, "读取内核文件失败")
		return
	}
	sum := sha256.Sum256(kernel)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), rel.SHA256) {
		RespondError(w, http.StatusInternalServerError, "内核文件校验失败，请在内核管理重新上传")
		return
	}

	upstream := requestBaseURL(r) + "/sub"
	configJSON := fmt.Sprintf("{\n  \"_note\": \"xray slim package (rendered per user, keep token private)\",\n  \"upstream_url\": \"%s\",\n  \"token\": \"%s\",\n  \"channel\": \"%s\"\n}\n",
		upstream, token, channel)
	versionJSON := fmt.Sprintf("{\"version\":%q,\"sha256\":%q,\"channel\":%q}\n", rel.Version, rel.SHA256, rel.Channel)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, data []byte, method uint16) error {
		fw, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: method})
		if err != nil {
			return err
		}
		_, err = fw.Write(data)
		return err
	}
	if err := add("xray.exe", kernel, zip.Store); err != nil {
		RespondError(w, http.StatusInternalServerError, "打包失败: "+err.Error())
		return
	}
	if err := add("launch.ps1", []byte(noder.XrayLauncherPS1), zip.Deflate); err != nil {
		RespondError(w, http.StatusInternalServerError, "打包失败: "+err.Error())
		return
	}
	if err := add("start.bat", []byte(noder.XrayLauncherBat), zip.Deflate); err != nil {
		RespondError(w, http.StatusInternalServerError, "打包失败: "+err.Error())
		return
	}
	if err := add("config.json", []byte(configJSON), zip.Deflate); err != nil {
		RespondError(w, http.StatusInternalServerError, "打包失败: "+err.Error())
		return
	}
	if err := add("version.json", []byte(versionJSON), zip.Deflate); err != nil {
		RespondError(w, http.StatusInternalServerError, "打包失败: "+err.Error())
		return
	}
	if err := zw.Close(); err != nil {
		RespondError(w, http.StatusInternalServerError, "打包失败: "+err.Error())
		return
	}

	safeVersion := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, rel.Version)
	outName := fmt.Sprintf("xray-slim-%s-%s.zip", channel, safeVersion)

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", buf.Len()))
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, outName))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}
