//go:build android && cgo

package main

/*
#include <stdlib.h>
#include <jni.h>
#include "android_runtime_jni_helpers.h"
*/
import "C"

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	coreruntime "github.com/metacubex/mihomo/runtime"
	runtimecontract "github.com/oceanbluecloud/UgreenConnect/runtime-contract"
)

var nativeRuntime struct {
	mu           sync.Mutex
	supervisor   *supervisor
	closeLog     func()
	lastResponse runtimecontract.NativeRuntimeResponse
}

//export UgreenConnectRuntimeStart
func UgreenConnectRuntimeStart(bootstrapJson *C.char) *C.char {
	nativeRuntime.mu.Lock()
	defer nativeRuntime.mu.Unlock()

	if nativeRuntime.supervisor != nil {
		return nativeRuntimeResponseCString(nativeRuntimeStatusLocked("native host runtime already started"))
	}

	var bootstrap runtimecontract.AndroidBootstrap
	payload := cString(bootstrapJson)
	if err := json.Unmarshal([]byte(payload), &bootstrap); err != nil {
		return nativeRuntimeErrorCString(400, "BOOTSTRAP_INVALID", fmt.Sprintf("invalid bootstrap json: %v", err))
	}

	cfg, err := configFromAndroidBootstrap(bootstrap)
	if err != nil {
		return nativeRuntimeErrorCString(400, "BOOTSTRAP_INVALID", err.Error())
	}

	closeLog, err := setupHostLogging(cfg)
	if err != nil {
		return nativeRuntimeErrorCString(500, "LOG_INIT_FAILED", err.Error())
	}

	s, _, err := startHostRuntime(cfg)
	if err != nil {
		closeLog()
		return nativeRuntimeErrorCString(500, "HOST_RUNTIME_START_FAILED", err.Error())
	}

	nativeRuntime.supervisor = s
	nativeRuntime.closeLog = closeLog
	nativeRuntime.lastResponse = nativeRuntimeStatusLocked("native host runtime started")
	return nativeRuntimeResponseCString(nativeRuntime.lastResponse)
}

//export UgreenConnectRuntimeStartTunnel
func UgreenConnectRuntimeStartTunnel(dataplaneSpecJson *C.char, tunFd C.int, capabilitiesJson *C.char) *C.char {
	nativeRuntime.mu.Lock()
	s := nativeRuntime.supervisor
	nativeRuntime.mu.Unlock()
	if s == nil {
		return nativeRuntimeErrorCString(409, "RUNTIME_NOT_STARTED", "native host runtime is not started")
	}
	if strings.TrimSpace(cString(dataplaneSpecJson)) == "" {
		return nativeRuntimeErrorCString(400, "DATAPLANE_SPEC_INVALID", "dataplane spec json is empty")
	}
	_ = capabilitiesJson
	if s.cfg.embeddedCore {
		specJSON := cString(dataplaneSpecJson)
		if err := coreruntime.ApplyAndroidTunBridgeAttachSpec(specJSON, int(tunFd)); err != nil {
			return nativeRuntimeErrorCString(500, "TUN_ATTACH_FAILED", err.Error())
		}
		s.rememberAttachedDataplaneSpecJSON(specJSON)
		s.setConnectState("CONNECTED", "", "")
	} else {
		resp := s.runtimeAttachTunFD(int(tunFd))
		if code, _ := resp["code"].(int); code != 0 {
			msg, _ := resp["message"].(string)
			return nativeRuntimeErrorCString(500, "TUN_ATTACH_FAILED", msg)
		}
	}
	return UgreenConnectRuntimeStatus()
}

//export UgreenConnectRuntimeConnect
func UgreenConnectRuntimeConnect(dataplaneSpecJson *C.char, tunFd C.int) *C.char {
	return UgreenConnectRuntimeStartTunnel(dataplaneSpecJson, tunFd, nil)
}

//export UgreenConnectRuntimeStopTunnel
func UgreenConnectRuntimeStopTunnel() *C.char {
	nativeRuntime.mu.Lock()
	s := nativeRuntime.supervisor
	nativeRuntime.mu.Unlock()
	if s == nil {
		return nativeRuntimeResponseCString(runtimecontract.NativeRuntimeResponse{
			Success:      true,
			Message:      "native tunnel already stopped",
			BackendState: "IDLE",
			Summary:      "native tunnel already stopped",
		})
	}
	if s.cfg.embeddedCore {
		if err := coreruntime.ApplyAndroidTunBridgeDetach(); err != nil {
			return nativeRuntimeErrorCString(500, "TUN_DETACH_FAILED", err.Error())
		}
	} else {
		s.runtimeDetachTun()
	}
	return UgreenConnectRuntimeStatus()
}

//export UgreenConnectRuntimeConnectControlPlane
func UgreenConnectRuntimeConnectControlPlane() *C.char {
	nativeRuntime.mu.Lock()
	s := nativeRuntime.supervisor
	nativeRuntime.mu.Unlock()
	if s == nil {
		return nativeRuntimeErrorCString(409, "RUNTIME_NOT_STARTED", "native host runtime is not started")
	}
	resp := s.runtimeConnectControlPlane()
	status := s.getConnectStatus()
	summary := strings.TrimSpace(resp.Message)
	if summary == "" {
		summary = "native host runtime control-plane connected"
	}
	result := nativeRuntimeStatusResponse(summary, status)
	result.LoginState = nativeRuntimeLoginState()
	result.Success = responseOK(resp)
	if !result.Success {
		result.Code = 500
		if strings.TrimSpace(result.ErrorCode) == "" {
			result.ErrorCode = "CONNECT_CONTROL_PLANE_FAILED"
		}
		if strings.TrimSpace(result.ErrorMessage) == "" {
			result.ErrorMessage = summary
		}
	}
	return nativeRuntimeResponseCString(result)
}

//export UgreenConnectRuntimeDisconnect
func UgreenConnectRuntimeDisconnect() *C.char {
	nativeRuntime.mu.Lock()
	s := nativeRuntime.supervisor
	nativeRuntime.mu.Unlock()
	if s == nil {
		return nativeRuntimeResponseCString(runtimecontract.NativeRuntimeResponse{
			Success:      true,
			Message:      "native host runtime already stopped",
			BackendState: "IDLE",
			Summary:      "native host runtime already stopped",
		})
	}
	if s.cfg.embeddedCore {
		if err := coreruntime.ApplyAndroidTunBridgeDetach(); err != nil {
			return nativeRuntimeErrorCString(500, "TUN_DETACH_FAILED", err.Error())
		}
	} else {
		s.runtimeDetachTun()
	}
	resp := s.runtimeDisconnect()
	if !responseOK(resp) {
		return nativeRuntimeErrorCString(500, "DISCONNECT_FAILED", resp.Message)
	}
	return UgreenConnectRuntimeStatus()
}

//export UgreenConnectRuntimeStop
func UgreenConnectRuntimeStop() *C.char {
	nativeRuntime.mu.Lock()
	defer nativeRuntime.mu.Unlock()

	if nativeRuntime.supervisor == nil {
		return nativeRuntimeResponseCString(runtimecontract.NativeRuntimeResponse{
			Success:      true,
			Message:      "native host runtime already stopped",
			BackendState: "IDLE",
			Summary:      "native host runtime already stopped",
		})
	}
	err := shutdownHostRuntime(nativeRuntime.supervisor, nil)
	if nativeRuntime.closeLog != nil {
		nativeRuntime.closeLog()
	}
	nativeRuntime.supervisor = nil
	nativeRuntime.closeLog = nil
	if err != nil {
		return nativeRuntimeErrorCString(500, "RUNTIME_STOP_FAILED", err.Error())
	}
	return nativeRuntimeResponseCString(runtimecontract.NativeRuntimeResponse{
		Success:      true,
		Message:      "native host runtime stopped",
		BackendState: "IDLE",
		Summary:      "native host runtime stopped",
	})
}

//export UgreenConnectRuntimeStatus
func UgreenConnectRuntimeStatus() *C.char {
	nativeRuntime.mu.Lock()
	defer nativeRuntime.mu.Unlock()
	return nativeRuntimeResponseCString(nativeRuntimeStatusLocked("native host runtime status"))
}

//export UgreenConnectRuntimeRegisterCapabilities
func UgreenConnectRuntimeRegisterCapabilities(capabilityJson *C.char) *C.char {
	_ = capabilityJson
	return nativeRuntimeResponseCString(runtimecontract.NativeRuntimeResponse{
		Success:                 true,
		Message:                 "native host runtime capabilities registered",
		BackendState:            nativeRuntimeBackendState(),
		Summary:                 "native host runtime capabilities registered",
		ProtectCapabilityReady:  true,
		OwnerUIDCapabilityReady: true,
	})
}

//export UgreenConnectRuntimeSyncSession
func UgreenConnectRuntimeSyncSession(sessionJson *C.char) *C.char {
	payload := strings.TrimSpace(cString(sessionJson))
	if payload == "" {
		return nativeRuntimeErrorCString(400, "SESSION_INVALID", "session json is empty")
	}
	nativeRuntime.mu.Lock()
	s := nativeRuntime.supervisor
	nativeRuntime.mu.Unlock()
	if s == nil {
		return nativeRuntimeErrorCString(409, "RUNTIME_NOT_STARTED", "native host runtime is not started")
	}
	if s.authGateway == nil {
		return nativeRuntimeErrorCString(500, "SESSION_IMPORT_FAILED", "native host auth gateway is unavailable")
	}
	if err := s.authGateway.importSessionBytes([]byte(payload)); err != nil {
		return nativeRuntimeErrorCString(400, "SESSION_IMPORT_FAILED", err.Error())
	}
	s.ensureRuntimeCacheForStartupSession(filepath.Join(s.cfg.runtimeDir, "auth-session.json"))
	s.syncMessagePumpWithSessionAndConn()
	return nativeRuntimeResponseCString(runtimecontract.NativeRuntimeResponse{
		Success:      true,
		Message:      "native host runtime session synced",
		BackendState: nativeRuntimeBackendState(),
		Summary:      "native host runtime session synced",
	})
}

//export UgreenConnectRuntimeLogin
func UgreenConnectRuntimeLogin(loginJSON *C.char) *C.char {
	payload := strings.TrimSpace(cString(loginJSON))
	if payload == "" {
		return nativeRuntimeErrorCString(400, "LOGIN_INVALID", "login json is empty")
	}
	var probe map[string]any
	if err := json.Unmarshal([]byte(payload), &probe); err != nil {
		return nativeRuntimeErrorCString(400, "LOGIN_INVALID", fmt.Sprintf("invalid login json: %v", err))
	}
	g, errResp := nativeRuntimeAuthGateway()
	if errResp != nil {
		return errResp
	}
	resp, err := g.Login(context.Background(), LoginRequest{Body: []byte(payload)})
	if err != nil {
		return nativeRuntimeErrorCString(502, "LOGIN_FAILED", err.Error())
	}
	return nativeRuntimeAuthResponseCString("native host auth login", resp)
}

//export UgreenConnectRuntimeLogout
func UgreenConnectRuntimeLogout() *C.char {
	g, errResp := nativeRuntimeAuthGateway()
	if errResp != nil {
		return errResp
	}
	if err := g.Logout(context.Background()); err != nil {
		return nativeRuntimeErrorCString(502, "LOGOUT_FAILED", err.Error())
	}
	return nativeRuntimeResponseCString(runtimecontract.NativeRuntimeResponse{
		Success:      true,
		Code:         0,
		Message:      "native host auth logout",
		BackendState: nativeRuntimeBackendState(),
		Summary:      "native host auth logout",
	})
}

//export UgreenConnectRuntimeRefreshToken
func UgreenConnectRuntimeRefreshToken() *C.char {
	g, errResp := nativeRuntimeAuthGateway()
	if errResp != nil {
		return errResp
	}
	resp, err := g.Refresh(context.Background())
	if err != nil {
		return nativeRuntimeErrorCString(401, "REFRESH_FAILED", err.Error())
	}
	return nativeRuntimeAuthResponseCString("native host auth refresh", resp)
}

//export UgreenConnectRuntimeAuthStatus
func UgreenConnectRuntimeAuthStatus() *C.char {
	nativeRuntime.mu.Lock()
	defer nativeRuntime.mu.Unlock()
	return nativeRuntimeResponseCString(nativeRuntimeStatusLocked("native host auth status"))
}

//export UgreenConnectRuntimeGetAccount
func UgreenConnectRuntimeGetAccount() *C.char {
	g, errResp := nativeRuntimeAuthGateway()
	if errResp != nil {
		return errResp
	}
	resp, err := g.Account(context.Background())
	if err != nil {
		return nativeRuntimeErrorCString(401, "ACCOUNT_FAILED", err.Error())
	}
	return nativeRuntimeAuthResponseCString("native host auth account", resp)
}

//export UgreenConnectRuntimeHeartbeat
func UgreenConnectRuntimeHeartbeat() *C.char {
	g, errResp := nativeRuntimeAuthGateway()
	if errResp != nil {
		return errResp
	}
	if err := g.Heartbeat(context.Background()); err != nil {
		return nativeRuntimeErrorCString(401, "HEARTBEAT_FAILED", err.Error())
	}
	return nativeRuntimeResponseCString(runtimecontract.NativeRuntimeResponse{
		Success:      true,
		Code:         0,
		Message:      "native host auth heartbeat",
		BackendState: nativeRuntimeBackendState(),
		Summary:      "native host auth heartbeat",
	})
}

//export UgreenConnectRuntimeFree
func UgreenConnectRuntimeFree(ptr *C.char) {
	C.free(unsafe.Pointer(ptr))
}

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeRegisterCapabilities
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeRegisterCapabilities(env *C.JNIEnv, _ C.jclass, capabilityJson C.jstring) C.jstring {
	payload := jStringToGoString(env, capabilityJson)
	cPayload := C.CString(payload)
	defer C.free(unsafe.Pointer(cPayload))
	result := UgreenConnectRuntimeRegisterCapabilities(cPayload)
	defer UgreenConnectRuntimeFree(result)
	return C.ugreenconnect_c_to_jstring(env, result)
}

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeSyncSession
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeSyncSession(env *C.JNIEnv, _ C.jclass, sessionJson C.jstring) C.jstring {
	payload := jStringToGoString(env, sessionJson)
	cPayload := C.CString(payload)
	defer C.free(unsafe.Pointer(cPayload))
	result := UgreenConnectRuntimeSyncSession(cPayload)
	defer UgreenConnectRuntimeFree(result)
	return C.ugreenconnect_c_to_jstring(env, result)
}

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeLogin
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeLogin(env *C.JNIEnv, _ C.jclass, loginJson C.jstring) C.jstring {
	payload := jStringToGoString(env, loginJson)
	cPayload := C.CString(payload)
	defer C.free(unsafe.Pointer(cPayload))
	result := UgreenConnectRuntimeLogin(cPayload)
	defer UgreenConnectRuntimeFree(result)
	return C.ugreenconnect_c_to_jstring(env, result)
}

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeLogout
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeLogout(env *C.JNIEnv, _ C.jclass) C.jstring {
	result := UgreenConnectRuntimeLogout()
	defer UgreenConnectRuntimeFree(result)
	return C.ugreenconnect_c_to_jstring(env, result)
}

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeRefreshToken
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeRefreshToken(env *C.JNIEnv, _ C.jclass) C.jstring {
	result := UgreenConnectRuntimeRefreshToken()
	defer UgreenConnectRuntimeFree(result)
	return C.ugreenconnect_c_to_jstring(env, result)
}

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeAuthStatus
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeAuthStatus(env *C.JNIEnv, _ C.jclass) C.jstring {
	result := UgreenConnectRuntimeAuthStatus()
	defer UgreenConnectRuntimeFree(result)
	return C.ugreenconnect_c_to_jstring(env, result)
}

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeGetAccount
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeGetAccount(env *C.JNIEnv, _ C.jclass) C.jstring {
	result := UgreenConnectRuntimeGetAccount()
	defer UgreenConnectRuntimeFree(result)
	return C.ugreenconnect_c_to_jstring(env, result)
}

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeHeartbeat
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeHeartbeat(env *C.JNIEnv, _ C.jclass) C.jstring {
	result := UgreenConnectRuntimeHeartbeat()
	defer UgreenConnectRuntimeFree(result)
	return C.ugreenconnect_c_to_jstring(env, result)
}

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeStartRuntime
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeStartRuntime(env *C.JNIEnv, _ C.jclass, bootstrapJson C.jstring) C.jstring {
	payload := jStringToGoString(env, bootstrapJson)
	cPayload := C.CString(payload)
	defer C.free(unsafe.Pointer(cPayload))
	result := UgreenConnectRuntimeStart(cPayload)
	defer UgreenConnectRuntimeFree(result)
	return C.ugreenconnect_c_to_jstring(env, result)
}

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeConnect
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeConnect(env *C.JNIEnv, _ C.jclass, dataplaneSpecJson C.jstring, tunFd C.jint) C.jstring {
	payload := jStringToGoString(env, dataplaneSpecJson)
	cPayload := C.CString(payload)
	defer C.free(unsafe.Pointer(cPayload))
	result := UgreenConnectRuntimeConnect(cPayload, C.int(tunFd))
	defer UgreenConnectRuntimeFree(result)
	return C.ugreenconnect_c_to_jstring(env, result)
}

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeStartTunnel
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeStartTunnel(env *C.JNIEnv, _ C.jclass, dataplaneSpecJson C.jstring, tunFd C.jint, capabilitiesJson C.jstring) C.jstring {
	payload := jStringToGoString(env, dataplaneSpecJson)
	cPayload := C.CString(payload)
	defer C.free(unsafe.Pointer(cPayload))
	capabilities := jStringToGoString(env, capabilitiesJson)
	cCapabilities := C.CString(capabilities)
	defer C.free(unsafe.Pointer(cCapabilities))
	result := UgreenConnectRuntimeStartTunnel(cPayload, C.int(tunFd), cCapabilities)
	defer UgreenConnectRuntimeFree(result)
	return C.ugreenconnect_c_to_jstring(env, result)
}

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeStopTunnel
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeStopTunnel(env *C.JNIEnv, _ C.jclass) C.jstring {
	result := UgreenConnectRuntimeStopTunnel()
	defer UgreenConnectRuntimeFree(result)
	return C.ugreenconnect_c_to_jstring(env, result)
}

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeConnectControlPlane
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeConnectControlPlane(env *C.JNIEnv, _ C.jclass) C.jstring {
	result := UgreenConnectRuntimeConnectControlPlane()
	defer UgreenConnectRuntimeFree(result)
	return C.ugreenconnect_c_to_jstring(env, result)
}

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeDisconnect
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeDisconnect(env *C.JNIEnv, _ C.jclass) C.jstring {
	result := UgreenConnectRuntimeDisconnect()
	defer UgreenConnectRuntimeFree(result)
	return C.ugreenconnect_c_to_jstring(env, result)
}

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeStopRuntime
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeStopRuntime(env *C.JNIEnv, _ C.jclass) C.jstring {
	result := UgreenConnectRuntimeStop()
	defer UgreenConnectRuntimeFree(result)
	return C.ugreenconnect_c_to_jstring(env, result)
}

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeStatus
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeStatus(env *C.JNIEnv, _ C.jclass) C.jstring {
	result := UgreenConnectRuntimeStatus()
	defer UgreenConnectRuntimeFree(result)
	return C.ugreenconnect_c_to_jstring(env, result)
}

func configFromAndroidBootstrap(bootstrap runtimecontract.AndroidBootstrap) (config, error) {
	runtimeDir := strings.TrimSpace(bootstrap.RuntimeDir)
	homeDir := strings.TrimSpace(bootstrap.HomeDir)
	if runtimeDir == "" {
		runtimeDir = homeDir
	}
	if homeDir == "" {
		homeDir = runtimeDir
	}
	if runtimeDir == "" {
		return config{}, fmt.Errorf("runtimeDir is required")
	}
	if homeDir == "" {
		return config{}, fmt.Errorf("homeDir is required")
	}
	logDir := strings.TrimSpace(bootstrap.LogDir)
	if logDir == "" {
		logDir = filepath.Join(runtimeDir, "logs")
	}
	configPath := strings.TrimSpace(bootstrap.ConfigPath)
	if configPath == "" {
		configPath = filepath.Join(runtimeDir, "config.yaml")
	}
	controller := strings.TrimSpace(bootstrap.Controller)
	controllerType := strings.TrimSpace(bootstrap.ControllerType)
	if controllerType == "" {
		controllerType = string(controllerUnix)
	}
	if controller == "" {
		controller = filepath.Join(runtimeDir, "mihomo-controller.sock")
	}
	cfg := config{
		coreBin:                       strings.TrimSpace(bootstrap.CoreBin),
		homeDir:                       homeDir,
		configPath:                    configPath,
		runtimeDir:                    runtimeDir,
		logDir:                        logDir,
		controllerTyp:                 controllerKind(controllerType),
		controller:                    controller,
		embeddedCore:                  true,
		restartDelay:                  2 * time.Second,
		maxRestarts:                   5,
		restartWindow:                 5 * time.Minute,
		hostAPI:                       "",
		hostAPISecret:                 strings.TrimSpace(bootstrap.HostAPISecret),
		businessAPIBaseURL:            strings.TrimRight(strings.TrimSpace(bootstrap.BusinessAPIBaseURL), "/"),
		ctrlAPIBaseURL:                strings.TrimRight(strings.TrimSpace(bootstrap.CtrlAPIBaseURL), "/"),
		businessAPITimeout:            10 * time.Second,
		ctrlAuthMode:                  ctrlAuthAuto,
		ctrlDevice:                    "edge",
		ctrlSignSalt:                  defaultCtrlSignSalt,
		glxEnforceTunnel:              true,
		glxTransport:                  glxTransportUDP,
		glxDataPayloadMode:            "raw_ip",
		tunStack:                      "mixed",
		tunICMPMode:                   "proxy",
		deferRouteTableUntilConnected: true,
		strictTargetRouteLabel:        true,
		ipSNCacheTTL:                  60 * time.Second,
		snNELCacheTTL:                 300 * time.Second,
		routeResolverTimeout:          3 * time.Second,
		mqttGatewayAutoStart:          true,
		mqttGatewayConfig:             strings.TrimSpace(bootstrap.MqttGatewayConfig),
		mqttGatewayBaseURL:            "http://127.0.0.1:18092",
		mqttGatewayEmbedded:           true,
	}
	if cfg.businessAPIBaseURL == "" {
		cfg.businessAPIBaseURL = "http://app.v4.oceanbluecloud.com"
	}
	if cfg.ctrlAPIBaseURL == "" {
		cfg.ctrlAPIBaseURL = "http://ctrl.v4.oceanbluecloud.com"
	}
	if cfg.coreBin == "" && !cfg.embeddedCore {
		return config{}, fmt.Errorf("coreBin is required")
	}
	return cfg, nil
}

func nativeRuntimeStatusLocked(summary string) runtimecontract.NativeRuntimeResponse {
	s := nativeRuntime.supervisor
	if s == nil {
		return runtimecontract.NativeRuntimeResponse{
			Success:      true,
			Code:         0,
			Message:      summary,
			BackendState: "IDLE",
			Summary:      summary,
		}
	}
	status := s.getConnectStatus()
	result := nativeRuntimeStatusResponse(summary, status)
	if s.authGateway != nil {
		result.LoginState = s.authGateway.hasValidSession()
	}
	return result
}

func nativeRuntimeStatusResponse(summary string, status connectStatusData) runtimecontract.NativeRuntimeResponse {
	// dataplaneReady: true when Host state is CONNECTED, or when Core's physical TUN is
	// attached (native runtime path where VpnService attaches TUN before Host finishes
	// control-plane work). Checking attachMode avoids requiring state==CONNECTED when the
	// bridge is already up but Host is still in e.g. FETCHING_LINKS.
	dataplaneReady := status.State == "CONNECTED" ||
		strings.EqualFold(strings.TrimSpace(status.AndroidTunAttachMode), "attached")
	return runtimecontract.NativeRuntimeResponse{
		Success:                true,
		Code:                   0,
		Message:                summary,
		BackendState:           status.State,
		ControlPlaneConnected:  status.State != "" && status.State != "IDLE" && status.State != "DISCONNECTED",
		TunAttachReady:         status.AndroidTunAttachReady,
		DataplaneReady:         dataplaneReady,
		Summary:                summary,
		ErrorCode:              status.ErrorCode,
		ErrorMessage:           status.ErrorMessage,
		ProtectCapabilityReady: true,
	}
}

func nativeRuntimeBackendState() string {
	nativeRuntime.mu.Lock()
	defer nativeRuntime.mu.Unlock()
	if nativeRuntime.supervisor == nil {
		return "IDLE"
	}
	return nativeRuntime.supervisor.getConnectStatus().State
}

func nativeRuntimeLoginState() bool {
	nativeRuntime.mu.Lock()
	defer nativeRuntime.mu.Unlock()
	if nativeRuntime.supervisor == nil || nativeRuntime.supervisor.authGateway == nil {
		return false
	}
	return nativeRuntime.supervisor.authGateway.hasValidSession()
}

func nativeRuntimeAuthGateway() (*authGateway, *C.char) {
	nativeRuntime.mu.Lock()
	s := nativeRuntime.supervisor
	nativeRuntime.mu.Unlock()
	if s == nil {
		return nil, nativeRuntimeErrorCString(409, "RUNTIME_NOT_STARTED", "native host runtime is not started")
	}
	if s.authGateway == nil {
		return nil, nativeRuntimeErrorCString(500, "AUTH_GATEWAY_UNAVAILABLE", "native host auth gateway is unavailable")
	}
	return s.authGateway, nil
}

func nativeRuntimeAuthResponseCString(summary string, resp authServiceResponse) *C.char {
	code, message, data := parseAuthServiceEnvelope(resp.Body)
	success := resp.Status < 300 && (code == nil || *code == 0 || *code == 200)
	if message == "" {
		message = summary
	}
	responseCode := 0
	if code != nil {
		responseCode = *code
	}
	if !success && responseCode == 0 {
		responseCode = resp.Status
	}
	return nativeRuntimeResponseCString(runtimecontract.NativeRuntimeResponse{
		Success:      success,
		Code:         responseCode,
		Message:      message,
		Data:         data,
		BackendState: nativeRuntimeBackendState(),
		Summary:      message,
	})
}

func parseAuthServiceEnvelope(body []byte) (*int, string, json.RawMessage) {
	if len(body) == 0 {
		return nil, "", nil
	}
	var envelope struct {
		Code    *int            `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, "", json.RawMessage(body)
	}
	return envelope.Code, envelope.Message, envelope.Data
}

func nativeRuntimeErrorCString(code int, errorCode string, message string) *C.char {
	return nativeRuntimeResponseCString(runtimecontract.NativeRuntimeResponse{
		Success:      false,
		Code:         code,
		Message:      message,
		BackendState: nativeRuntimeBackendState(),
		Summary:      message,
		ErrorCode:    errorCode,
		ErrorMessage: message,
	})
}

func nativeRuntimeResponseCString(value runtimecontract.NativeRuntimeResponse) *C.char {
	payload, err := json.Marshal(value)
	if err != nil {
		payload = []byte(`{"success":false,"code":500,"message":"marshal native runtime response failed","backendState":"FAILED","errorCode":"MARSHAL_FAILED","errorMessage":"marshal native runtime response failed"}`)
	}
	return C.CString(string(payload))
}

func cString(value *C.char) string {
	if value == nil {
		return ""
	}
	return C.GoString(value)
}

func jStringToGoString(env *C.JNIEnv, value C.jstring) string {
	cValue := C.ugreenconnect_jstring_to_c(env, value)
	if cValue == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(cValue))
	return C.GoString(cValue)
}
