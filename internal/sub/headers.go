package sub

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

const (
	FormatV2Ray = "v2ray"
	FormatClash = "clash"
)

// DetectFormat determines subscription output format from explicit query parameter or User-Agent.
func DetectFormat(queryFormat, userAgent string) string {
	switch strings.ToLower(strings.TrimSpace(queryFormat)) {
	case "clash", "mihomo", "yaml":
		return FormatClash
	case "v2ray", "base64", "xray", "mihomo-uri", "shadowrocket":
		return FormatV2Ray
	}

	ua := strings.ToLower(userAgent)
	clashKeywords := []string{"clash", "mihomo", "stash", "flclash", "verge"}
	for _, kw := range clashKeywords {
		if strings.Contains(ua, kw) {
			return FormatClash
		}
	}
	return FormatV2Ray
}

// FormatUserInfo builds the standard Subscription-Userinfo header value.
func FormatUserInfo(u model.User) string {
	var expireUnix int64
	if u.ExpiresAt != nil {
		expireUnix = u.ExpiresAt.Unix()
	}
	return fmt.Sprintf("upload=%d; download=%d; total=%d; expire=%d",
		u.TrafficUpBytes, u.TrafficDownBytes, u.TrafficLimitBytes, expireUnix)
}

// WriteSubscriptionHeaders writes standard subscription metadata headers.
func WriteSubscriptionHeaders(w http.ResponseWriter, u model.User, settings model.SiteSettings, format string) {
	title := strings.TrimSpace(settings.SubTitle)
	if title == "" {
		title = strings.TrimSpace(settings.SiteName)
	}
	if title == "" {
		title = "3x-ui-portal"
	}
	interval := settings.SubUpdateInterval
	if interval <= 0 {
		interval = 24
	}

	resetDate := "none"
	if u.NextResetAt != nil {
		resetDate = u.NextResetAt.Format("2006-01-02")
	}
	expireDate := "never"
	if u.ExpiresAt != nil {
		expireDate = u.ExpiresAt.Format("2006-01-02")
	}

	w.Header().Set("Subscription-Userinfo", FormatUserInfo(u))
	w.Header().Set("X-Traffic-Used", strconv.FormatInt(u.TrafficUsedBytes, 10))
	w.Header().Set("X-Traffic-Total", strconv.FormatInt(u.TrafficLimitBytes, 10))
	w.Header().Set("X-Traffic-Reset-Date", resetDate)
	w.Header().Set("X-Expire-Date", expireDate)
	w.Header().Set("Profile-Title", "base64:"+base64.StdEncoding.EncodeToString([]byte(title)))
	w.Header().Set("Profile-Update-Interval", strconv.Itoa(interval))
	w.Header().Set("Cache-Control", "no-store")

	if format == FormatClash {
		baseName := SanitizeProfileFilename(settings.ClashProfileName, settings.SiteName, model.DefaultClashProfileName)
		w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s.yaml", baseName))
	} else {
		baseName := SanitizeProfileFilename(settings.ClashProfileName, settings.SiteName, "portal-sub")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s.txt", baseName))
	}
}

// SanitizeProfileFilename produces an unquoted-safe ASCII filename stem free of header injection
// or path traversal characters. Falls back to siteName, then fallback (e.g. "portal-clash").
func SanitizeProfileFilename(profileName, siteName, fallback string) string {
	for _, candidate := range []string{profileName, siteName} {
		if cleaned := cleanProfileStem(candidate); cleaned != "" {
			return cleaned
		}
	}
	if cleaned := cleanProfileStem(fallback); cleaned != "" {
		return cleaned
	}
	return model.DefaultClashProfileName
}

func cleanProfileStem(raw string) string {
	if idx := strings.IndexAny(raw, "\r\n"); idx >= 0 {
		raw = raw[:idx]
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Strip control characters and CR/LF completely to prevent header injection.
	var sb strings.Builder
	sb.Grow(len(s))
	lastDash := false
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			continue
		}
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' {
			sb.WriteRune(r)
			lastDash = false
		} else if r == '-' || r == ' ' {
			if !lastDash && sb.Len() > 0 {
				sb.WriteByte('-')
				lastDash = true
			}
		}
	}
	out := sb.String()
	// Prevent path traversal sequences like ".."
	for strings.Contains(out, "..") {
		out = strings.ReplaceAll(out, "..", ".")
	}
	out = strings.Trim(out, ".-_")
	// Strip trailing .yaml / .yml / .txt extensions so callers do not double-append.
	lower := strings.ToLower(out)
	for _, ext := range []string{".yaml", ".yml", ".txt"} {
		if strings.HasSuffix(lower, ext) {
			out = out[:len(out)-len(ext)]
			out = strings.Trim(out, ".-_")
			break
		}
	}
	if len(out) > 64 {
		out = strings.Trim(out[:64], ".-_")
	}
	return out
}
