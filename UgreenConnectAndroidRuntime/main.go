package main

/*
#include <stdlib.h>
#include <jni.h>
#include "jni_helpers.h"
*/
import "C"

import (
	"encoding/json"
	"sync"
	"unsafe"

	runtimecontract "github.com/oceanbluecloud/UgreenConnect/runtime-contract"
)

type runtimeState struct {
	started                 bool
	connected               bool
	bootstrap               runtimecontract.AndroidBootstrap
	dataplaneSpec           runtimecontract.DataplaneSpec
	bootstrapBytes          int
	dataplaneSpecBytes      int
	tunFd                   int
	protectCapabilityReady  bool
	ownerUidCapabilityReady bool
}

var (
	mu    sync.Mutex
	state runtimeState
)

//export UgreenConnectRuntimeRegisterCapabilities
func UgreenConnectRuntimeRegisterCapabilities(capabilityJson *C.char) *C.char {
	mu.Lock()
	defer mu.Unlock()

	payload := goString(capabilityJson)
	state.protectCapabilityReady = payload != ""
	state.ownerUidCapabilityReady = payload != ""
	return responseCString(runtimecontract.NativeRuntimeResponse{
		Success:                 true,
		Message:                 "native runtime capabilities registered",
		BackendState:            backendStateLocked(),
		Summary:                 "native runtime capabilities registered",
		ProtectCapabilityReady:  state.protectCapabilityReady,
		OwnerUIDCapabilityReady: state.ownerUidCapabilityReady,
	})
}

//export UgreenConnectRuntimeStart
func UgreenConnectRuntimeStart(bootstrapJson *C.char) *C.char {
	mu.Lock()
	defer mu.Unlock()

	payload := goString(bootstrapJson)
	var bootstrap runtimecontract.AndroidBootstrap
	if err := json.Unmarshal([]byte(payload), &bootstrap); err != nil {
		return errorResponseCString(400, "BOOTSTRAP_INVALID", "invalid native runtime bootstrap json: "+err.Error())
	}
	state.started = true
	state.bootstrap = bootstrap
	state.bootstrapBytes = len(payload)
	return responseCString(statusLocked("native runtime stub started"))
}

//export UgreenConnectRuntimeConnect
func UgreenConnectRuntimeConnect(dataplaneSpecJson *C.char, tunFd C.int) *C.char {
	mu.Lock()
	defer mu.Unlock()

	if !state.started {
		return responseCString(runtimecontract.NativeRuntimeResponse{
			Success:      false,
			Code:         409,
			Message:      "native runtime is not started",
			BackendState: backendStateLocked(),
			ErrorCode:    "RUNTIME_NOT_STARTED",
			ErrorMessage: "native runtime is not started",
		})
	}
	payload := goString(dataplaneSpecJson)
	var spec runtimecontract.DataplaneSpec
	if err := json.Unmarshal([]byte(payload), &spec); err != nil {
		return errorResponseCString(400, "DATAPLANE_SPEC_INVALID", "invalid native runtime dataplane spec json: "+err.Error())
	}
	state.connected = true
	state.dataplaneSpec = spec
	state.dataplaneSpecBytes = len(payload)
	state.tunFd = int(tunFd)
	return responseCString(statusLocked("native runtime stub connected"))
}

//export UgreenConnectRuntimeDisconnect
func UgreenConnectRuntimeDisconnect() *C.char {
	mu.Lock()
	defer mu.Unlock()

	state.connected = false
	state.dataplaneSpec = runtimecontract.DataplaneSpec{}
	state.dataplaneSpecBytes = 0
	state.tunFd = 0
	return responseCString(statusLocked("native runtime stub disconnected"))
}

//export UgreenConnectRuntimeStop
func UgreenConnectRuntimeStop() *C.char {
	mu.Lock()
	defer mu.Unlock()

	state = runtimeState{}
	return responseCString(statusLocked("native runtime stub stopped"))
}

//export UgreenConnectRuntimeStatus
func UgreenConnectRuntimeStatus() *C.char {
	mu.Lock()
	defer mu.Unlock()

	return responseCString(statusLocked("native runtime stub status"))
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

func statusLocked(summary string) runtimecontract.NativeRuntimeResponse {
	return runtimecontract.NativeRuntimeResponse{
		Success:                 true,
		Message:                 summary,
		BackendState:            backendStateLocked(),
		ControlPlaneConnected:   state.started,
		TunAttachReady:          state.started,
		DataplaneReady:          state.connected,
		Summary:                 summary,
		BootstrapBytes:          state.bootstrapBytes,
		DataplaneSpecBytes:      state.dataplaneSpecBytes,
		TunFd:                   state.tunFd,
		ProtectCapabilityReady:  state.protectCapabilityReady,
		OwnerUIDCapabilityReady: state.ownerUidCapabilityReady,
	}
}

func backendStateLocked() string {
	if state.connected {
		return "CONNECTED"
	}
	if state.started {
		return "STARTED"
	}
	return "IDLE"
}

func goString(value *C.char) string {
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

func errorResponseCString(code int, errorCode string, message string) *C.char {
	return responseCString(runtimecontract.NativeRuntimeResponse{
		Success:      false,
		Code:         code,
		Message:      message,
		BackendState: backendStateLocked(),
		ErrorCode:    errorCode,
		ErrorMessage: message,
	})
}

func responseCString(value runtimecontract.NativeRuntimeResponse) *C.char {
	return C.CString(responseString(value))
}

func responseString(value runtimecontract.NativeRuntimeResponse) string {
	payload, err := json.Marshal(value)
	if err != nil {
		payload = []byte(`{"success":false,"code":500,"message":"marshal native runtime response failed","backendState":"FAILED","errorCode":"MARSHAL_FAILED","errorMessage":"marshal native runtime response failed"}`)
	}
	return string(payload)
}

func main() {}
