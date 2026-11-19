## ADDED Requirements

### Requirement: Host MUST be the sole owner of runtime auth session

The Android host auth integration MUST make UgreenConnectHost the sole owner of runtime auth tokens and session persistence.

#### Scenario: Login completes via JNI
- **WHEN** `nativeLogin` returns `{"success": true, ...}`
- **THEN** the token MUST be stored only in Host `auth-session.json`
- **AND** `AuthStore` MUST NOT receive or persist the token
- **AND** no subsequent `nativeSyncSession` call MUST be required for Host to be authenticated

#### Scenario: Login fails
- **WHEN** `nativeLogin` returns `{"success": false, ...}`
- **THEN** Host MUST NOT write any partial token to disk
- **AND** Android UI MUST display the error and remain on the login screen

---

### Requirement: JNI wrapper MUST follow the existing Go export naming convention

All new Go JNI entry points MUST follow the same two-layer pattern as existing functions in `android_runtime_export.go`.

#### Scenario: New auth JNI function is added
- **WHEN** a new auth JNI function (e.g. `nativeLogin`) is added
- **THEN** Go MUST export both:
  1. A C-callable function: `//export UgreenConnectRuntimeLogin`
  2. A Java JNI wrapper: `//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeLogin`
- **AND** the Java wrapper MUST follow the exact pattern of existing wrappers (e.g. `Java_com_oceanbluecloud_..._NativeRuntimeBridge_nativeSyncSession`)

#### Scenario: Kotlin declares external fun
- **WHEN** Kotlin declares `external fun nativeLogin(loginJson: String): String`
- **THEN** the Go Java JNI symbol `Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeLogin` MUST exist in the compiled `.so`
- **AND** the symbol MUST resolve at `System.loadLibrary` time without `UnsatisfiedLinkError`

---

### Requirement: All new auth JNI functions MUST return the existing NativeRuntimeResponseParser envelope

All new auth JNI functions MUST return JSON compatible with the existing `NativeRuntimeResponseParser` contract.

#### Scenario: Successful operation
- **WHEN** a new auth JNI function completes successfully
- **THEN** the returned JSON MUST contain `"success": true`, integer `"code"`, and string `"message"`
- **AND** MAY include a `"data"` object with operation-specific fields
- **AND** MUST NOT use `"ok"` as the success field (incompatible with `NativeRuntimeResponseParser.result()`)

#### Scenario: Failed operation
- **WHEN** a new auth JNI function encounters an error
- **THEN** the returned JSON MUST contain `"success": false`, a non-zero integer `"code"`, and a non-empty `"message"` string

#### Scenario: Kotlin parses result
- **WHEN** `AndroidHostAuth` receives a result string from a JNI auth call
- **THEN** it MUST parse it using `NativeRuntimeResponseParser.result()` or `NativeRuntimeResponseParser.status()`
- **AND** MUST NOT introduce a new `HostApiResult` parser

---

### Requirement: AndroidHostAuth MUST be in the same package as NativeRuntimeBridge

`AndroidHostAuth` MUST live in `com.oceanbluecloud.ugreenconnect.runtime.android` because `NativeRuntimeBridge` is an `internal object` in that package.

#### Scenario: AndroidHostAuth calls NativeRuntimeBridge
- **WHEN** `AndroidHostAuth` is compiled
- **THEN** it MUST reside in package `com.oceanbluecloud.ugreenconnect.runtime.android`
- **AND** MUST access `NativeRuntimeBridge` directly without reflection or public re-export

---

### Requirement: Host heartbeat service method MUST internally call token refresh before heartbeat

The Host heartbeat service method MUST own the refresh-before-heartbeat behavior currently performed by Android `HeartbeatManager`.

#### Scenario: nativeHeartbeat is called with a near-expiry token
- **WHEN** `nativeHeartbeat()` is called and the stored token is near expiry or already expired
- **THEN** `authGateway.Heartbeat()` MUST attempt token refresh first (equivalent to `handleRefresh` logic)
- **AND** only proceed to call cloud `/api/heartbeat` if refresh succeeded or token is still valid
- **AND** if refresh fails and token is expired, MUST return `{"success": false, "code": <session-invalid-code>, "message": "..."}`

#### Scenario: nativeHeartbeat is called with a valid token
- **WHEN** `nativeHeartbeat()` is called and the token is valid
- **THEN** MUST proceed directly to cloud `/api/heartbeat` without refresh
- **AND** MUST return `{"success": true}` on heartbeat success

---

### Requirement: AuthStore MUST remove token fields and MUST NOT remove non-auth fields

Only token/session fields are moved to Host ownership. Application settings fields in AuthStore MUST be preserved.

#### Scenario: Token fields are removed from AuthStore
- **WHEN** the migration is complete
- **THEN** `AuthStore` MUST NOT contain or write any of: `auth.access_token`, `auth.refresh_token`, `auth.token_info`, `auth.token_expire_in_seconds`, `auth.login_timestamp`, `auth.login_info`

#### Scenario: Non-auth application settings fields are preserved
- **WHEN** the migration is complete
- **THEN** `AuthStore` MUST still contain and function correctly for:
  - `auth.username` (remembered username)
  - `auth.password` (remembered password for remember-password feature)
  - `auth.remember_password` (remember-password checkbox state)
  - `auth.agreement_accepted` (agreement acceptance state)
  - `auth.terminal_code` (terminal code cache)
  - `app.language_tag` and `app.language_switch_timestamp` (language setting)
  - `app.privacy_dialog_accepted` (privacy dialog state)

---

### Requirement: Host runtime MUST be observable as ready before Login UI accepts input

Android MUST observe Host runtime readiness before enabling Login UI input.

#### Scenario: App cold start — Host initializes successfully
- **WHEN** the app launches and Host initializes successfully
- **THEN** `nativeAuthStatus()` MUST return a valid JSON response within 5 seconds
- **AND** the runtime readiness `StateFlow` MUST emit `READY`
- **AND** LoginScreen input MUST be enabled only after `READY` is observed

#### Scenario: App cold start — Host fails to initialize
- **WHEN** `nativeAuthStatus()` does not return a valid response within 5 seconds
- **THEN** the runtime readiness `StateFlow` MUST emit `FAILED`
- **AND** LoginScreen MUST display a runtime initialization error
- **AND** MUST NOT fall back to calling `LoginApi` directly

#### Scenario: Host ready definition
- **WHEN** `nativeAuthStatus()` returns any of `{"success": true, ...}` or `{"success": false, "code": <auth-error>}`
- **THEN** Host is considered READY (it can respond; it need not be logged in)
- **AND** a network error or malformed response MUST NOT be treated as READY

---

### Requirement: Android UI MUST NOT call cloud auth endpoints directly

Android UI MUST route auth operations through `AndroidHostAuth` instead of direct cloud auth API clients.

#### Scenario: Login call from Android
- **WHEN** the user submits login credentials
- **THEN** `AndroidHostAuth.login(loginJson)` MUST be the sole initiator
- **AND** MUST NOT construct any `LoginApi` HTTP client call
- **AND** MUST NOT call `nativeSyncSession` as part of the login flow

#### Scenario: Logout call from Android
- **WHEN** the user initiates logout
- **THEN** the sequence MUST be, in order:
  1. Android data-plane cleanup — detach native tunnel and stop `UgreenConnectVpn`
  2. `nativeDisconnect()` — Host stops control-plane and data-plane and clears Android TUN fd ownership
  3. `AndroidHostAuth.logout()` — Host clears `auth-session.json` and calls cloud `/logout`
  4. Local residue cleanup — remove or invalidate account-scoped runtime artifacts
- **AND** `nativeLogout()` MUST NOT call `VpnService.stopSelf()`
- **AND** cleanup MUST complete before a new account login is allowed to attach data-plane

#### Scenario: Logout or app exit leaves no stale Android data-plane residue
- **WHEN** logout or app exit cleanup completes
- **THEN** `dataplane-spec.json` MUST NOT contain the previous account's TUN spec
- **AND** `core-tun-bridge.json` MUST either be absent or contain `attached=false`
- **AND** Host MUST clear in-memory Android TUN fd state (`androidTunFD` / `androidTunHold`)
- **AND** Host MUST clear any remembered attached dataplane spec for the previous session
- **AND** the next login MUST NOT treat a previous account's bridge status as currently attached

---

### Requirement: nativeSyncSession MUST NOT appear in any new code path

`nativeSyncSession` MUST be deprecated and excluded from new login or connection code paths.

#### Scenario: Login completes
- **WHEN** `nativeLogin` returns successfully
- **THEN** the Android connection flow MUST proceed without calling `nativeSyncSession`

#### Scenario: Code review
- **WHEN** code that triggers login or connection is reviewed
- **THEN** `nativeSyncSession` MUST NOT appear in any non-deprecated call path
