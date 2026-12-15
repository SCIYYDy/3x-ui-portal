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
	case "v2ray", "base64", "xray", "shadowrocket":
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
		w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="portal-clash.yaml"`)
	} else {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="portal-sub.txt"`)
	}
}
