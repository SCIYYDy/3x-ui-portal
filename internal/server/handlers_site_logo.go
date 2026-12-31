package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

const maxSiteLogoBytes = 2 << 20 // 2 MB

var allowedSiteLogoFiles = map[string]string{
	"site-logo.png":  "image/png",
	"site-logo.ico":  "image/x-icon",
	"site-logo.webp": "image/webp",
	"site-logo.jpg":  "image/jpeg",
}

func resolveDataDir(cfg config.Config) string {
	if strings.TrimSpace(cfg.DataDir) != "" {
		return cfg.DataDir
	}
	if strings.TrimSpace(cfg.DBPath) != "" && cfg.DBPath != ":memory:" {
		return filepath.Dir(cfg.DBPath)
	}
	if strings.TrimSpace(cfg.DownloadsDir) != "" {
		return filepath.Dir(cfg.DownloadsDir)
	}
	return ""
}

func detectSiteLogoFormat(data []byte) (ext string, contentType string, ok bool) {
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}) {
		return "png", "image/png", true
	}
	if len(data) >= 4 && bytes.Equal(data[:4], []byte{0x00, 0x00, 0x01, 0x00}) {
		return "ico", "image/x-icon", true
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "webp", "image/webp", true
	}
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return "jpg", "image/jpeg", true
	}
	return "", "", false
}

func siteLogoFilePath(dataDir, fileName string) (string, bool) {
	if strings.TrimSpace(dataDir) == "" {
		return "", false
	}
	if _, ok := allowedSiteLogoFiles[fileName]; !ok {
		return "", false
	}
	cleanDir := filepath.Clean(dataDir)
	joined := filepath.Join(cleanDir, fileName)
	if filepath.Dir(joined) != cleanDir {
		return "", false
	}
	return joined, true
}

func writeSiteLogoAtomic(dir, filename string, data []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filename+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	destPath, ok := siteLogoFilePath(dir, filename)
	if !ok {
		_ = os.Remove(tmpPath)
		return errors.New("invalid site logo filename")
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func removeSiteLogoFiles(dataDir, keepFileName string) {
	if strings.TrimSpace(dataDir) == "" {
		return
	}
	for name := range allowedSiteLogoFiles {
		if name == keepFileName {
			continue
		}
		if p, ok := siteLogoFilePath(dataDir, name); ok {
			_ = os.Remove(p)
		}
	}
}

func (s *Server) statActiveSiteLogo(ctx context.Context) (model.SiteLogoMeta, string, bool) {
	meta, ok, err := s.store.GetSiteLogoMeta(ctx)
	if err != nil || !ok {
		return model.SiteLogoMeta{}, "", false
	}
	expectedCT, validName := allowedSiteLogoFiles[meta.FileName]
	if !validName {
		return model.SiteLogoMeta{}, "", false
	}
	dataDir := resolveDataDir(s.cfg)
	fullPath, ok := siteLogoFilePath(dataDir, meta.FileName)
	if !ok {
		return model.SiteLogoMeta{}, "", false
	}
	info, err := os.Stat(fullPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxSiteLogoBytes {
		return model.SiteLogoMeta{}, "", false
	}
	meta.ContentType = expectedCT
	return meta, fullPath, true
}

func (s *Server) currentSiteLogoURL(ctx context.Context) string {
	meta, _, ok := s.statActiveSiteLogo(ctx)
	if !ok || strings.TrimSpace(meta.Version) == "" {
		return ""
	}
	return "/api/public/site-logo?v=" + meta.Version
}

func (s *Server) loadActiveSiteLogo(ctx context.Context) (model.SiteLogoMeta, []byte, bool) {
	meta, fullPath, ok := s.statActiveSiteLogo(ctx)
	if !ok {
		return model.SiteLogoMeta{}, nil, false
	}
	data, err := os.ReadFile(fullPath)
	if err != nil || len(data) == 0 || len(data) > maxSiteLogoBytes {
		return model.SiteLogoMeta{}, nil, false
	}
	_, detectedCT, validMagic := detectSiteLogoFormat(data)
	if !validMagic || detectedCT != meta.ContentType {
		return model.SiteLogoMeta{}, nil, false
	}
	return meta, data, true
}

func (s *Server) handleAdminUploadSiteLogo(w http.ResponseWriter, r *http.Request) {
	dataDir := resolveDataDir(s.cfg)
	if dataDir == "" {
		writeError(w, http.StatusInternalServerError, "数据目录未配置")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxSiteLogoBytes+(1<<20))
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "图标文件大小不能超过 2 MB")
			return
		}
		writeError(w, http.StatusBadRequest, "解析上传文件失败")
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	file, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "请选择要上传的图标文件")
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxSiteLogoBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "图标文件大小不能超过 2 MB")
			return
		}
		writeError(w, http.StatusBadRequest, "读取上传文件失败")
		return
	}
	if len(data) == 0 {
		writeError(w, http.StatusBadRequest, "上传的图标文件不能为空")
		return
	}
	if len(data) > maxSiteLogoBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "图标文件大小不能超过 2 MB")
		return
	}

	ext, contentType, ok := detectSiteLogoFormat(data)
	if !ok {
		writeError(w, http.StatusBadRequest, "仅支持 PNG、ICO、WebP、JPEG 格式图片（禁止 SVG 或非图像文件）")
		return
	}

	fileName := "site-logo." + ext
	if _, valid := allowedSiteLogoFiles[fileName]; !valid {
		writeError(w, http.StatusBadRequest, "不支持的图标格式")
		return
	}

	sum := sha256.Sum256(data)
	version := fmt.Sprintf("%d-%s", s.nowFunc().UnixMilli(), hex.EncodeToString(sum[:4]))
	if prev, prevOK, _ := s.store.GetSiteLogoMeta(r.Context()); prevOK && prev.Version == version {
		version = fmt.Sprintf("%s-%s", version, uuid.NewString()[:4])
	}

	if err := writeSiteLogoAtomic(dataDir, fileName, data); err != nil {
		writeError(w, http.StatusInternalServerError, "保存站点图标失败")
		return
	}

	meta := model.SiteLogoMeta{
		FileName:    fileName,
		ContentType: contentType,
		Version:     version,
	}
	if err := s.store.SetSiteLogoMeta(r.Context(), meta); err != nil {
		writeError(w, http.StatusInternalServerError, "保存站点图标元数据失败")
		return
	}
	removeSiteLogoFiles(dataDir, fileName)

	writeJSON(w, http.StatusOK, map[string]any{
		"site_logo_url": "/api/public/site-logo?v=" + version,
	})
}

func (s *Server) handleAdminDeleteSiteLogo(w http.ResponseWriter, r *http.Request) {
	dataDir := resolveDataDir(s.cfg)
	removeSiteLogoFiles(dataDir, "")
	if err := s.store.DeleteSiteLogoMeta(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "清除站点图标失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"site_logo_url": "",
	})
}

func writeSiteLogoSecurityHeaders(w http.ResponseWriter, contentType, cacheControl string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", cacheControl)
}

func (s *Server) handlePublicSiteLogo(w http.ResponseWriter, r *http.Request) {
	meta, data, ok := s.loadActiveSiteLogo(r.Context())
	if !ok {
		http.NotFound(w, r)
		return
	}
	cacheControl := "public, max-age=300"
	if strings.TrimSpace(r.URL.Query().Get("v")) != "" {
		cacheControl = "public, max-age=31536000, immutable"
	}
	writeSiteLogoSecurityHeaders(w, meta.ContentType, cacheControl)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleFavicon(w http.ResponseWriter, r *http.Request) {
	meta, data, ok := s.loadActiveSiteLogo(r.Context())
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeSiteLogoSecurityHeaders(w, meta.ContentType, "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
