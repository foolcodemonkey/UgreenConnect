package route

import (
	"testing"

	"github.com/metacubex/http"
	"github.com/metacubex/http/httptest"
)

func TestProfilerIsOnlyMountedForProtectedLocalController(t *testing.T) {
	tests := []struct {
		name          string
		allowProfiler bool
		secret        string
		authorization string
		wantStatus    int
	}{
		{name: "tcp controller has no profiler", wantStatus: http.StatusNotFound},
		{name: "pipe requires configured secret", allowProfiler: true, secret: "test-secret", wantStatus: http.StatusUnauthorized},
		{name: "authenticated pipe exposes profiler", allowProfiler: true, secret: "test-secret", authorization: "Bearer test-secret", wantStatus: http.StatusOK},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler := router(true, test.allowProfiler, test.secret, "", Cors{})
			request := httptest.NewRequest(http.MethodGet, "/debug/pprof/", nil)
			if test.authorization != "" {
				request.Header.Set("Authorization", test.authorization)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d body=%s", response.Code, test.wantStatus, response.Body.String())
			}
		})
	}
}
