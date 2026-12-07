package handler

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"strings"

	"noder"
	"noder/internal/db"
	"noder/internal/model"
	"noder/internal/service/file"
)

// 瘦包：内核 + launcher 脚本 + 按用户渲染的 config.yaml，打成 ZIP 给外部用户下载。
// 其他 zip 一律拿掉：本地上传 zip 直接 400，远程拉取的 zip 仅作普通文件原样代理
// （download.go 不再做模板渲染），存量 zip 包由 PurgeDeprecatedZips 在启动期清理。

// HandleSingPack 按用户动态打出瘦包：
// GET /dl/sing-pack?token={user_token|sub_tok_*}&channel=stable|beta
func HandleSingPack(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token == "" {
		RespondError(w, http.StatusUnauthorized, "缺少鉴权 Token (请使用 ?token=xxx)")
		return
	}
	user, err := getActiveUser(r.Context(), token)
	if err != nil {
		HandleAPIError(w, err)
		return
	}
	channel := normalizeSingboxChannel(r.URL.Query().Get("channel"))
	if channel != "stable" && channel != "beta" {
		RespondError(w, http.StatusBadRequest, "channel must be stable or beta")
		return
	}

	var rel model.SingboxRelease
	if err := db.DB.NewSelect().Model(&rel).
		Where("arch = ? AND platform = ? AND channel = ? AND is_active = ?", "amd64", "windows", channel, true).
		Order("id DESC").Limit(1).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "该通道暂无可用内核，请先在内核管理上传")
		return
	}

	kernel, err := os.ReadFile(singboxStoredPath(rel.StoredName))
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
	configYAML := fmt.Sprintf("# sing-box 一键启动包（服务端按用户渲染，token 请勿外传）\n"+
		"# user: %s\n"+
		"upstream_url: \"%s\"\n"+
		"token: \"%s\"\n"+
		"config_file: \"config.json\"\n"+
		"sing_box_bin: \"./sing-box.exe\"\n"+
		"channel: \"%s\"\n"+
		"version_file: \"version.json\"\n",
		user.Name, upstream, token, channel)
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
	if err := add("sing-box.exe", kernel, zip.Store); err != nil {
		RespondError(w, http.StatusInternalServerError, "打包失败: "+err.Error())
		return
	}
	if err := add("launch.ps1", []byte(noder.SingLauncherPS1), zip.Deflate); err != nil {
		RespondError(w, http.StatusInternalServerError, "打包失败: "+err.Error())
		return
	}
	if err := add("start.bat", []byte(noder.SingLauncherBat), zip.Deflate); err != nil {
		RespondError(w, http.StatusInternalServerError, "打包失败: "+err.Error())
		return
	}
	if err := add("config.yaml", []byte(configYAML), zip.Deflate); err != nil {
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
	outName := fmt.Sprintf("singbox-slim-%s-%s.zip", channel, safeVersion)

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", buf.Len()))
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, outName))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// PurgeDeprecatedZips 删除全部存量 zip 分发包（记录 + 磁盘文件），幂等。
// 瘦包上线后唯一的用户 ZIP 出口是 /dl/sing-pack；远程拉取的新 zip 仅作普通文件代理。
func PurgeDeprecatedZips(ctx context.Context) (count int, freedBytes int64, err error) {
	var zips []model.DistFile
	if err := db.DB.NewSelect().Model(&zips).Where("file_type = ?", "zip").Scan(ctx); err != nil {
		return 0, 0, err
	}
	for i := range zips {
		z := &zips[i]
		path := file.StoredFilePath(z)
		size := z.Size
		if st, serr := os.Stat(path); serr == nil {
			size = st.Size()
		}
		_ = os.Remove(path)
		if _, derr := db.DB.NewDelete().Model((*model.DistFile)(nil)).Where("id = ?", z.ID).Exec(ctx); derr != nil {
			continue
		}
		count++
		freedBytes += size
	}
	return count, freedBytes, nil
}
