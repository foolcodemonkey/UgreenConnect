package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCloseCoreGLXSessionsRejectsUndrainedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/runtime/glx/close" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"error","closed":1,"drained":false,"remaining":1}`))
	}))
	defer server.Close()

	err := closeCoreGLXSessionsByController(controllerTCP, strings.TrimPrefix(server.URL, "http://"), "", "manual_disconnect")
	if err == nil || !strings.Contains(err.Error(), "drain incomplete") {
		t.Fatalf("error=%v want drain incomplete", err)
	}
}

func TestCloseCoreGLXSessionsAcceptsDrainedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","closed":1,"drained":true,"remaining":0}`))
	}))
	defer server.Close()

	if err := closeCoreGLXSessionsByController(controllerTCP, strings.TrimPrefix(server.URL, "http://"), "", "manual_disconnect"); err != nil {
		t.Fatalf("closeCoreGLXSessionsByController: %v", err)
	}
}
