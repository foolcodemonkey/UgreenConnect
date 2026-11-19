param(
    [string]$OutputDir = "",
    [ValidateSet("Host", "Stub")]
    [string]$RuntimeSource = "Host"
)

$ErrorActionPreference = "Stop"

function Write-Step([string]$Message) {
    Write-Host "[android-runtime-arm64] $Message" -ForegroundColor Cyan
}

function Require-Command([string]$Name) {
    if (-not (Get-Command $Name -ErrorAction SilentlyContinue)) {
        throw "$Name not found in PATH"
    }
}

function Resolve-NdkRoot {
    $candidates = @(
        $env:ANDROID_NDK_HOME,
        $env:ANDROID_NDK_ROOT,
        $(if ($env:ANDROID_HOME) { Join-Path $env:ANDROID_HOME "ndk" } else { "" }),
        $(if ($env:ANDROID_SDK_ROOT) { Join-Path $env:ANDROID_SDK_ROOT "ndk" } else { "" }),
        $(if ($env:LOCALAPPDATA) { Join-Path $env:LOCALAPPDATA "Android\Sdk\ndk" } else { "" }),
        "C:\Android\Sdk\ndk"
    ) | Where-Object { -not [string]::IsNullOrWhiteSpace($_) }

    foreach ($candidate in $candidates) {
        if (-not (Test-Path $candidate)) {
            continue
        }
        if (-not (Get-Item $candidate).PSIsContainer) {
            continue
        }
        $toolchain = Join-Path $candidate "toolchains\llvm\prebuilt\windows-x86_64"
        if (Test-Path $toolchain) {
            return $candidate
        }
        $versions = Get-ChildItem -Path $candidate -Directory -ErrorAction SilentlyContinue |
            Sort-Object Name -Descending
        foreach ($version in $versions) {
            $toolchain = Join-Path $version.FullName "toolchains\llvm\prebuilt\windows-x86_64"
            if (Test-Path $toolchain) {
                return $version.FullName
            }
        }
    }

    throw "Android NDK not found. Set ANDROID_NDK_HOME or ANDROID_NDK_ROOT before building libugreenconnect_runtime.so."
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

$runtimeDir = if ($RuntimeSource -eq "Host") {
    Join-Path $srcRoot "UgreenConnectHost"
} else {
    Join-Path $srcRoot "UgreenConnectAndroidRuntime"
}
$jniArm64Dir = Join-Path $OutputDir "jniLibs\arm64-v8a"
$runtimeSoPath = Join-Path $jniArm64Dir "libugreenconnect_runtime.so"

Require-Command "go"
$ndkRoot = Resolve-NdkRoot
$clang = Join-Path $ndkRoot "toolchains\llvm\prebuilt\windows-x86_64\bin\aarch64-linux-android24-clang.cmd"
if (-not (Test-Path $clang)) {
    throw "Android clang not found: $clang"
}

Ensure-Directory $jniArm64Dir

Write-Step "Source Root: $srcRoot"
Write-Step "Output Dir:  $OutputDir"
Write-Step "NDK Root:    $ndkRoot"
Write-Step "Runtime Source: $RuntimeSource"
Write-Step (& go version)

$previousGoos = $env:GOOS
$previousGoarch = $env:GOARCH
$previousCgo = $env:CGO_ENABLED
$previousCc = $env:CC

try {
    $env:GOOS = "android"
    $env:GOARCH = "arm64"
    $env:CGO_ENABLED = "1"
    $env:CC = $clang

    Push-Location $runtimeDir
    try {
        & go build -buildmode=c-shared -trimpath -ldflags "-s -w -buildid=" -o $runtimeSoPath .
        if ($LASTEXITCODE -ne 0) { throw "build Android runtime .so failed" }
    }
    finally {
        Pop-Location
    }
}
finally {
    $env:GOOS = $previousGoos
    $env:GOARCH = $previousGoarch
    $env:CGO_ENABLED = $previousCgo
    $env:CC = $previousCc
}

Write-Step "Runtime .so ready: $runtimeSoPath"
