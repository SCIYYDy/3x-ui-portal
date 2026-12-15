package server

import (
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/SCIYYDy/3x-ui-portal/internal/honeypot"
)

func (s *Server) resolveHoneypotStatusPath() string {
	if p := strings.TrimSpace(s.cfg.HoneypotStatusPath); p != "" {
		return p
	}
	if d := strings.TrimSpace(s.cfg.DataDir); d != "" {
		return filepath.Join(d, "honeypot-status.json")
	}
	return ""
}

func (s *Server) handleAdminHoneypotStatus(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	limit := honeypot.DefaultLimit
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		if n, err := strconv.Atoi(rawLimit); err == nil {
			limit = n
		}
	}

	res := honeypot.LoadStatus(s.resolveHoneypotStatusPath(), s.nowFunc(), q, limit)
	writeJSON(w, http.StatusOK, res)
}
