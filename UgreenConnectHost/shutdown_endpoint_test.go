package main

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// TestRequestSelfShutdownIdempotent 验证 requestSelfShutdown 只能抢占一次，
// 第二次调用会返回 false（用于 /host/shutdown 重复请求的 409 行为）。
func TestRequestSelfShutdownIdempotent(t *testing.T) {
	saved := hostExitProcess
	defer func() { hostExitProcess = saved }()
	var exits int32
	exited := make(chan struct{}, 1)
	hostExitProcess = func(code int) {
		atomic.AddInt32(&exits, 1)
		select {
		case exited <- struct{}{}:
		default:
		}
	}

	s := &supervisor{}
	if !s.requestSelfShutdown("test-first") {
		t.Fatalf("first requestSelfShutdown should succeed")
	}
	// 等异步 runSelfShutdown 调度起来（仅是覆盖进入路径）。
	time.Sleep(20 * time.Millisecond)
	if s.requestSelfShutdown("test-second") {
		t.Fatalf("second requestSelfShutdown should be rejected")
	}
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for asynchronous shutdown")
	}
	if atomic.LoadInt32(&exits) != 1 {
		t.Fatalf("exit calls = %d, want 1", atomic.LoadInt32(&exits))
	}
}

// TestAPIShutdownRejectsDuplicate 验证 /host/shutdown HTTP 端点对重复请求返回 409。
func TestAPIShutdownRejectsDuplicate(t *testing.T) {
	saved := hostExitProcess
	defer func() { hostExitProcess = saved }()
	exited := make(chan struct{}, 1)
	hostExitProcess = func(code int) { exited <- struct{}{} }

	s := &supervisor{}
	mux := http.NewServeMux()
	mux.HandleFunc("/host/shutdown", s.apiShutdown)

	srv := httptest.NewServer(mux)
	defer srv.Close()

	// 第一次请求：返回 200。
	resp1, err := http.Post(srv.URL+"/host/shutdown", "application/json", nil)
	if err != nil {
		t.Fatalf("first shutdown request failed: %v", err)
	}
	resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("first shutdown status=%d, want 200", resp1.StatusCode)
	}

	// 第二次请求：已被抢占，应返回 409。
	resp2, err := http.Post(srv.URL+"/host/shutdown", "application/json", nil)
	if err != nil {
		t.Fatalf("second shutdown request failed: %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusConflict {
		t.Fatalf("second shutdown status=%d, want 409", resp2.StatusCode)
	}
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for asynchronous shutdown")
	}
}

// TestAPIShutdownRejectsNonPost 验证 /host/shutdown 拒绝非 POST 请求。
func TestAPIShutdownRejectsNonPost(t *testing.T) {
	saved := hostExitProcess
	defer func() { hostExitProcess = saved }()
	hostExitProcess = func(code int) {}

	s := &supervisor{}
	mux := http.NewServeMux()
	mux.HandleFunc("/host/shutdown", s.apiShutdown)

	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/host/shutdown")
	if err != nil {
		t.Fatalf("get shutdown failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("non-POST status=%d, want 405", resp.StatusCode)
	}
}

// TestStartParentWatchdogSkipsInvalidPID 验证 parentPID<=0 时 watchdog 不启动。
func TestStartParentWatchdogSkipsInvalidPID(t *testing.T) {
	s := &supervisor{cfg: config{parentPID: 0}}
	s.startParentWatchdog()
	if s.parentWatchdogStop != nil {
		t.Fatalf("watchdog should not start when parentPID<=0")
	}

	s = &supervisor{cfg: config{parentPID: -1}}
	s.startParentWatchdog()
	if s.parentWatchdogStop != nil {
		t.Fatalf("watchdog should not start for negative parentPID")
	}
}
