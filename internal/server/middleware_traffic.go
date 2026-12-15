package server

import (
	"context"
	"net/http"

	"github.com/SCIYYDy/3x-ui-portal/internal/traffic"
)

const ctxKeyTrafficMeta ctxKey = "traffic_meta"

type trafficReqMeta struct {
	Category string
	Actor    string
	Target   string
}

func setTrafficActor(ctx context.Context, actor string) {
	if actor == "" {
		return
	}
	if meta, ok := ctx.Value(ctxKeyTrafficMeta).(*trafficReqMeta); ok && meta != nil {
		meta.Actor = actor
	}
}

func setTrafficTarget(ctx context.Context, category, target string) {
	if meta, ok := ctx.Value(ctxKeyTrafficMeta).(*trafficReqMeta); ok && meta != nil {
		if category != "" {
			meta.Category = category
		}
		if target != "" {
			meta.Target = target
		}
	}
}

type byteCountingResponseWriter struct {
	http.ResponseWriter
	statusCode   int
	bytesWritten int64
}

func (w *byteCountingResponseWriter) WriteHeader(code int) {
	w.statusCode = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *byteCountingResponseWriter) Write(p []byte) (int, error) {
	if w.statusCode == 0 {
		w.statusCode = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytesWritten += int64(n)
	return n, err
}

func (w *byteCountingResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// trafficMetricsMiddleware wraps responses to measure actual outgoing HTTP bytes
// (portal downloads, subscriptions, and web/API traffic) with minimal overhead.
func (s *Server) trafficMetricsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.traffic == nil || r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}

		meta := &trafficReqMeta{
			Category: traffic.CategoryPortalWeb,
			Target:   traffic.NormalizeLogPath(r.URL.Path),
		}
		cw := &byteCountingResponseWriter{ResponseWriter: w}
		ctx := context.WithValue(r.Context(), ctxKeyTrafficMeta, meta)

		next.ServeHTTP(cw, r.WithContext(ctx))

		var reqBytes int64
		if r.ContentLength > 0 {
			reqBytes = r.ContentLength
		}
		if cw.bytesWritten <= 0 && reqBytes <= 0 {
			return
		}
		s.traffic.RecordHTTP(meta.Category, s.clientIP(r), meta.Actor, meta.Target, reqBytes, cw.bytesWritten)
	})
}
