param(
    [string]$OutputDir = "",
    [switch]$PrepareOnly
)

$ErrorActionPreference = "Stop"

function Write-Step([string]$Message) {
    Write-Host "[android-arm64] $Message" -ForegroundColor Cyan
}

function Require-Command([string]$Name) {
    if (-not (Get-Command $Name -ErrorAction SilentlyContinue)) {
        throw "$Name not found in PATH"
    }
}

function Convert-ElfExecToDyn([string]$TargetPath) {
    $bytes = [System.IO.File]::ReadAllBytes($TargetPath)
    if ($bytes.Length -lt 18) {
        throw "ELF file too small: $TargetPath"
    }

    if ($bytes[0] -ne 0x7F -or $bytes[1] -ne 0x45 -or $bytes[2] -ne 0x4C -or $bytes[3] -ne 0x46) {
        throw "not an ELF file: $TargetPath"
    }

    $etype = [BitConverter]::ToUInt16($bytes, 16)
    if ($etype -eq 3) {
        Write-Step "already ET_DYN: $TargetPath"
        return
    }
    if ($etype -ne 2) {
        throw "unsupported ELF type $etype for $TargetPath"
    }

    $patched = [BitConverter]::GetBytes([UInt16]3)
    $bytes[16] = $patched[0]
    $bytes[17] = $patched[1]
    [System.IO.File]::WriteAllBytes($TargetPath, $bytes)
    Write-Step "patched ET_EXEC -> ET_DYN: $TargetPath"
}

function Ensure-Directory([string]$Path) {
    New-Item -ItemType Directory -Force -Path $Path | Out-Null
}

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$srcRoot = $scriptDir

if ([string]::IsNullOrWhiteSpace($OutputDir)) {
    $OutputDir = Join-Path $srcRoot "output\release\android"
}
$OutputDir = [System.IO.Path]::GetFullPath($OutputDir)

$coreDir = Join-Path $srcRoot "UgreenConnectCore"
$hostDir = Join-Path $srcRoot "UgreenConnectHost"

$binDir = Join-Path $OutputDir "bin"
$assetDir = Join-Path $OutputDir "assets"
$assetRoot = Join-Path $assetDir "ugreenconnect"
$assetRuntimeDir = Join-Path $assetRoot "runtime"
$jniArm64Dir = Join-Path $OutputDir "jniLibs\arm64-v8a"
$androidAppAssetDir = Join-Path $srcRoot "android_ugreenconnect\app\src\main\assets"
$androidRuntimeAssetDir = Join-Path $srcRoot "android_ugreenconnect\app\src\main\assets\ugreenconnect\runtime"

$coreBinPath = Join-Path $binDir "UgreenConnectCore"
$hostBinPath = Join-Path $binDir "UgreenConnectHost"
$coreSoPath = Join-Path $jniArm64Dir "libugreenconnect_core.so"
$hostSoPath = Join-Path $jniArm64Dir "libugreenconnect_host.so"
$apiRouteConfigPath = Join-Path $androidAppAssetDir "api_route_config.json"
$rootMqttConfigPath = Join-Path $androidAppAssetDir "mqtt-gateway.json"
$mqttConfigPath = Join-Path $androidRuntimeAssetDir "mqtt-gateway.json"
$bootstrapPath = Join-Path $assetRuntimeDir "host-android-bootstrap.json"
$readmePath = Join-Path $OutputDir "README.txt"

Require-Command "go"

Write-Step "Source Root: $srcRoot"
Write-Step "Output Dir:  $OutputDir"
Write-Step (& go version)

$env:GOOS = "android"
$env:GOARCH = "arm64"
$env:CGO_ENABLED = "0"

if (Test-Path $OutputDir) {
    Remove-Item -Recurse -Force $OutputDir
}

Ensure-Directory $binDir
Ensure-Directory $assetDir
Ensure-Directory $assetRuntimeDir
Ensure-Directory $jniArm64Dir

Write-Step "Building UgreenConnectCore..."
Push-Location $coreDir
try {
    & go build -tags with_gvisor -trimpath -ldflags "-s -w -buildid=" -o $coreBinPath .
    if ($LASTEXITCODE -ne 0) { throw "build core failed" }
}
finally {
    Pop-Location
}

Write-Step "Building UgreenConnectHost..."
Push-Location $hostDir
try {
    & go build -trimpath -ldflags "-s -w -buildid=" -o $hostBinPath .
    if ($LASTEXITCODE -ne 0) { throw "build host failed" }
}
finally {
    Pop-Location
}

Write-Step "Copying runtime assets..."
Copy-Item -Force (Join-Path $coreDir "app\config.yaml") (Join-Path $assetRuntimeDir "config.yaml")
$geoIpPath = Join-Path $coreDir "app\geoip.metadb"
if (Test-Path $geoIpPath) {
    Copy-Item -Force $geoIpPath (Join-Path $assetRuntimeDir "geoip.metadb")
}
if (-not (Test-Path $mqttConfigPath)) {
    throw "mqtt-gateway.json not found: $mqttConfigPath"
}
if (-not (Test-Path $apiRouteConfigPath)) {
    throw "api_route_config.json not found: $apiRouteConfigPath"
}
if (-not (Test-Path $rootMqttConfigPath)) {
    throw "root mqtt-gateway.json not found: $rootMqttConfigPath"
}
Copy-Item -Force $apiRouteConfigPath (Join-Path $assetDir "api_route_config.json")
Copy-Item -Force $rootMqttConfigPath (Join-Path $assetDir "mqtt-gateway.json")
Copy-Item -Force $mqttConfigPath (Join-Path $assetRuntimeDir "mqtt-gateway.json")

Write-Step "Generating Android app friendly native libs..."
Copy-Item -Force $coreBinPath $coreSoPath
Copy-Item -Force $hostBinPath $hostSoPath

Convert-ElfExecToDyn $coreSoPath
Convert-ElfExecToDyn $hostSoPath

$bootstrapJson = @'
{
  "coreBin": "__APP_FILES_DIR__/ugreenconnect/bin/UgreenConnectCore",
  "homeDir": "__APP_FILES_DIR__/ugreenconnect/runtime",
  "runtimeDir": "__APP_FILES_DIR__/ugreenconnect/runtime",
  "logDir": "__APP_FILES_DIR__/ugreenconnect/runtime/logs",
  "configPath": "__APP_FILES_DIR__/ugreenconnect/runtime/config.yaml",
  "hostApiSecret": "",
  "businessApiBaseUrl": "http://app.v4.oceanbluecloud.com",
  "ctrlApiBaseUrl": "http://ctrl.v4.oceanbluecloud.com",
  "controllerType": "unix",
  "controller": "__APP_FILES_DIR__/ugreenconnect/runtime/mihomo-controller.sock"
}
'@
$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[System.IO.File]::WriteAllText($bootstrapPath, $bootstrapJson, $utf8NoBom)

$readme = @'
Android release package generated by build-android-arm64.ps1

Output layout:

bin/
  UgreenConnectCore
  UgreenConnectHost

assets/ugreenconnect/runtime/
  config.yaml
  geoip.metadb
  host-android-bootstrap.json
  mqtt-gateway.json

jniLibs/arm64-v8a/
  libugreenconnect_core.so
  libugreenconnect_host.so

UgreenConnect-release.apk           ← assembled when -PrepareOnly is not set

Suggested Android app integration:
1) Point the Android module sourceSets to this output directory.
2) Package jniLibs/arm64-v8a/*.so directly from this folder into the APK.
3) Package assets/* directly from this folder into the APK.
4) On first run, copy assets into the app private runtime directory.
5) Copy or expose:
   - bin/UgreenConnectHost
   - bin/UgreenConnectCore
   into the app private executable directory, then chmod +x.
6) Replace __APP_FILES_DIR__ in host-android-bootstrap.json with the real app files dir.
7) Set UGREENCONNECT_BOOTSTRAP_FILE to that bootstrap json path before launching Host.
8) Start Host; Host will start Core via /system/bin/linker64 on Android.

Notes:
- This package follows the current two-process Android model: Host + Core.
- MQTT is embedded in Host; no separate mqtt-gateway binary is generated.
- mqtt-gateway.json is still required because the embedded Host reads MQTT runtime config from this file.
- libugreenconnect_*.so are app-packaging friendly copies of the same ELF payloads.
'@
[System.IO.File]::WriteAllText($readmePath, $readme, $utf8NoBom)

if (-not $PrepareOnly) {
    Write-Step "Invoking Gradle to package APK..."
    $gradleProjectDir = Join-Path $srcRoot "android_ugreenconnect"
    Push-Location $gradleProjectDir
    try {
        & .\gradlew.bat assembleRelease "-Pugreenconnect.useDebugSigning=true"
        if ($LASTEXITCODE -ne 0) { throw "gradle assembleRelease failed" }
    }
    finally {
        Pop-Location
    }

    $stagingApk = Join-Path $gradleProjectDir "app\build\outputs\apk\release\app-release.apk"
    if (-not (Test-Path $stagingApk)) {
        throw "APK not found after gradle build: $stagingApk"
    }

    Write-Step "Moving APK to output directory..."
    $finalApk = Join-Path $OutputDir "UgreenConnect-release.apk"
    if (Test-Path $finalApk) { Remove-Item $finalApk -Force }
    Move-Item $stagingApk $finalApk -Force
    Write-Step "APK ready: $finalApk"
}

Write-Step "Build finished."
Write-Step "Artifacts:"
Get-ChildItem $binDir | ForEach-Object { Write-Host "  bin: $($_.Name)" }
Get-ChildItem $jniArm64Dir | ForEach-Object { Write-Host "  jni: $($_.Name)" }
Get-ChildItem $assetRuntimeDir | ForEach-Object { Write-Host "  asset: $($_.Name)" }
if (-not $PrepareOnly -and (Test-Path (Join-Path $OutputDir "UgreenConnect-release.apk"))) {
    Write-Host "  apk: UgreenConnect-release.apk"
}
