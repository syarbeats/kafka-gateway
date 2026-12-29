package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func serve(router http.Handler, method, target, origin string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestCORS(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(CORS([]string{"https://app.example"}))
	router.Any("/x", func(c *gin.Context) { c.Status(http.StatusOK) })

	tests := []struct {
		name, method, origin string
		status               int
		allowOrigin          string
	}{
		{"no origin", "POST", "", 200, ""},
		{"same origin", "POST", "https://gw.example", 200, ""},
		{"allowed origin", "POST", "https://app.example", 200, "https://app.example"},
		{"preflight for allowed origin", "OPTIONS", "https://app.example", 204, "https://app.example"},
		{"write from another site", "POST", "https://evil.example", 403, ""},
		{"write from a local file", "POST", "null", 403, ""},
		{"read from another site is not shared", "GET", "https://evil.example", 200, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(router, tt.method, "https://gw.example/x", tt.origin)
			if rec.Code != tt.status {
				t.Errorf("status = %d, want %d", rec.Code, tt.status)
			}
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != tt.allowOrigin {
				t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, tt.allowOrigin)
			}
		})
	}
}

func TestMetricsLabels(t *testing.T) {
	gin.SetMode(gin.TestMode)
	httpRequestsTotal.Reset()
	router := gin.New()
	router.Use(Metrics())
	router.GET("/topics/:topic", func(c *gin.Context) { c.Status(http.StatusOK) })

	serve(router, "GET", "/topics/a", "")
	serve(router, "GET", "/topics/b", "")
	serve(router, "GET", "/%ff", "") // not valid UTF-8, which a label must be

	if got := testutil.ToFloat64(httpRequestsTotal.WithLabelValues("GET", "/topics/:topic", "200")); got != 2 {
		t.Errorf("requests by route = %v, want 2", got)
	}
	if got := testutil.ToFloat64(httpRequestsTotal.WithLabelValues("GET", "unmatched", "404")); got != 1 {
		t.Errorf("unmatched requests = %v, want 1", got)
	}
}
