param(
    [string]$OutputDir = "",
    [string]$Configuration = "Release",
    [switch]$SkipUi,
    [switch]$Clean,
    [string]$PackageDir = "",
    [string]$ISCCPath = "",
    [switch]$SkipInstaller,
    [switch]$InstallerOnly
)

$ErrorActionPreference = "Stop"

function Write-Step([string]$msg) {
    Write-Host "[release-x64] $msg" -ForegroundColor Cyan
}

function Require-Path([string]$PathValue, [string]$Label) {
    if (-not (Test-Path $PathValue)) {
        throw "$Label not found: $PathValue"
    }
}

function Stop-TargetProcessesIfRunning([string[]]$names) {
    foreach ($name in $names) {
        if ([string]::IsNullOrWhiteSpace($name)) { continue }
        $procs = Get-Process -Name $name -ErrorAction SilentlyContinue
        if ($null -eq $procs -or $procs.Count -eq 0) {
            Write-Step "Process not running: $name"
            continue
        }
        foreach ($p in $procs) {
            Write-Step "Stopping process: $($p.ProcessName) (pid=$($p.Id))"
            Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue
        }
    }
}

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$srcRoot = $scriptDir

$coreDir = Join-Path $srcRoot "UgreenConnectCore"
$hostDir = Join-Path $srcRoot "UgreenConnectHost"
$uiDir = Join-Path $srcRoot "UgreenConnectUI"
$uiProj = Join-Path $uiDir "UgreenConnect.csproj"

if ([string]::IsNullOrWhiteSpace($OutputDir)) {
    $OutputDir = Join-Path $srcRoot "output\release\windows"
}
if ([string]::IsNullOrWhiteSpace($PackageDir)) {
    $PackageDir = Join-Path $srcRoot "package"
}

$binDir = $OutputDir
$coreExe = Join-Path $binDir "UgreenConnectCore.exe"
$hostExe = Join-Path $binDir "UgreenConnectHost.exe"
$packageScript = Join-Path $srcRoot "package-windows-installer.ps1"

$outConfig = Join-Path $OutputDir "config"
$outLog = Join-Path $OutputDir "log"

Write-Step "============================================"
Write-Step "UgreenConnect Build Script (Flat Structure)"
Write-Step "============================================"
Write-Step ""
Write-Step "Source Root:    $srcRoot"
Write-Step "Core Dir:       $coreDir"
Write-Step "Host Dir:       $hostDir"
Write-Step "UI Project:     $uiProj"
Write-Step "Output Dir:     $OutputDir"
Write-Step "Package Dir:    $PackageDir"
Write-Step ""
Write-Step "Target Structure:"
Write-Step "  $OutputDir/"
Write-Step "  ├── *.exe (all binaries)"
Write-Step "  ├── *.dll (UI + system)"
Write-Step "  ├── config/ (yaml, json, metadb)"
Write-Step "  └── log/ (runtime logs)"
Write-Step ""

Write-Step "Checking target processes..."
Stop-TargetProcessesIfRunning @(
    "UgreenConnectCore",
    "UgreenConnectHost",
    "UgreenConnectUI"
)

if ($Clean -and (Test-Path $OutputDir)) {
    Write-Step "Clean output directory"
    Remove-Item -Recurse -Force $OutputDir
}

New-Item -ItemType Directory -Force -Path $binDir | Out-Null
New-Item -ItemType Directory -Force -Path $OutputDir | Out-Null
New-Item -ItemType Directory -Force -Path $outConfig | Out-Null
New-Item -ItemType Directory -Force -Path $outLog | Out-Null

# Remove legacy binary names unconditionally to avoid mixed artifacts.
$legacyBinaries = @(
    (Join-Path $OutputDir "mihomo.exe"),
    (Join-Path $OutputDir "mihomo-host.exe"),
    (Join-Path $OutputDir "mihomo-mqtt-gateway.exe"),
    (Join-Path $OutputDir "UgreenConnect.exe")
)
foreach ($legacyBin in $legacyBinaries) {
    if (Test-Path $legacyBin) {
        Remove-Item -Force $legacyBin -ErrorAction SilentlyContinue
        Write-Step "Removed legacy binary: $(Split-Path $legacyBin -Leaf)"
    }
}

if ($InstallerOnly) {
    Write-Step "InstallerOnly specified; skipping build and release refresh."
}
else {
    try {
        Write-Step "Preparing Go environment..."
        $env:GOOS = "windows"
        $env:GOARCH = "amd64"
        $env:GOAMD64 = "v3"
        $env:GOPROXY = "https://goproxy.cn,direct"

        Write-Step "Using system default Go cache (portable across machines)"
        $sysGoCache = (go env GOCACHE).Trim()
        $sysModCache = (go env GOMODCACHE).Trim()
        Write-Step "  GOCACHE:    $sysGoCache"
        Write-Step "  GOMODCACHE: $sysModCache"

        $oldEAP = $ErrorActionPreference
        $ErrorActionPreference = "Continue"

        Push-Location $coreDir
        try {
            Write-Step "Updating core dependencies..."
            & go get github.com/eclipse/paho.mqtt.golang@v1.5.1
            & go mod download
            & go mod tidy

            Write-Step "Building core (UgreenConnectCore)..."
            & go build -tags with_gvisor -trimpath -ldflags "-s -w" -o $coreExe .
            if ($LASTEXITCODE -ne 0) { throw "build core failed" }
            Write-Step "✓ Core build successful: $coreExe"
        }
        finally {
            Pop-Location
        }

        Push-Location $hostDir
        try {
            $hostGoMod = Join-Path $hostDir "go.mod"
            if (-not (Test-Path $hostGoMod)) {
                Write-Step "Initializing Host module (first time)..."
                & go mod init github.com/oceanbluecloud/UgreenConnect/mihomo-host
                & go mod tidy
            }
            Write-Step "Building host (UgreenConnectHost)..."
            & go build -trimpath -ldflags "-s -w" -o $hostExe .
            if ($LASTEXITCODE -ne 0) { throw "build host failed" }
            Write-Step "✓ Host build successful: $hostExe"
        }
        finally {
            Pop-Location
        }

        $ErrorActionPreference = $oldEAP

        if (-not $SkipUi) {
            Write-Step "Publishing UgreenConnect UI ($Configuration/win-x64)..."
            Push-Location $uiDir
            try {
                & dotnet publish $uiProj `
                    -c $Configuration `
                    -r win-x64 `
                    -p:Platform=x64 `
                    -p:WindowsPackageType=None `
                    -p:WindowsAppSDKSelfContained=true `
                    -p:WindowsAppSdkUndockedRegFreeWinRTInitialize=true `
                    -p:PublishTrimmed=false `
                    -p:PublishReadyToRun=false `
                    --self-contained true
                if ($LASTEXITCODE -ne 0) { throw "publish UI failed: $LASTEXITCODE" }
                Write-Step "✓ UI publish successful"
            }
            finally {
                Pop-Location
            }
        }
    }
    catch {
        Write-Step "❌ Build failed: $_"
        throw
    }

    Write-Step "`nCleaning old runtime files from previous builds..."

    $oldRuntimePaths = @(
        (Join-Path $srcRoot "bin"),
        (Join-Path $srcRoot "runtime"),
        (Join-Path $srcRoot "output\runtime"),
        (Join-Path $outConfig "logs"),
        (Join-Path $outConfig "host-runtime.json"),
        (Join-Path $outConfig "host.lock"),
        (Join-Path $outConfig "cache.db"),
        (Join-Path $OutputDir "log")
    )

    foreach ($path in $oldRuntimePaths) {
        if (Test-Path $path) {
            Remove-Item $path -Recurse -Force -ErrorAction SilentlyContinue
            Write-Host "  🗑️  Cleaned: $(Split-Path $path -Leaf)" -ForegroundColor DarkGray
        }
    }

    Write-Step "`nCopying config and resource files to output directory..."

    $appConfig = Join-Path $coreDir "app\config.yaml"
    $appGeo = Join-Path $coreDir "app\geoip.metadb"
    if (Test-Path $appConfig) {
        Copy-Item -Force $appConfig (Join-Path $outConfig "config.yaml")
        Write-Step "✓ Copied config.yaml → config/"
    }
    if (Test-Path $appGeo) {
        Copy-Item -Force $appGeo (Join-Path $outConfig "geoip.metadb")
        Write-Step "✓ Copied geoip.metadb → config/"
    }

    $gatewayConfigs = @(
        @{Src=Join-Path $coreDir "app\runtime\mqtt-gateway.json"; Dst="mqtt-gateway.json"},
        @{Src=Join-Path $coreDir "app\runtime\mqtt-gateway.test.json"; Dst="mqtt-gateway.test.json"},
        @{Src=Join-Path $coreDir "app\runtime\mqtt-gateway.prod.json"; Dst="mqtt-gateway.prod.json"}
    )
    foreach ($cfg in $gatewayConfigs) {
        if (Test-Path $cfg.Src) {
            Copy-Item -Force $cfg.Src (Join-Path $outConfig $cfg.Dst)
            Write-Step "✓ Copied $($cfg.Dst) → config/"
        }
    }

    if (-not (Test-Path (Join-Path $outConfig "mqtt-gateway.json"))) {
        $fallbackCandidates = @(
            "$outConfig\mqtt-gateway.test.json",
            "$outConfig\mqtt-gateway.prod.json"
        )
        foreach ($candidate in $fallbackCandidates) {
            if (Test-Path $candidate) {
                Copy-Item -Force $candidate (Join-Path $outConfig "mqtt-gateway.json")
                Write-Step "✓ Created mqtt-gateway.json from fallback: $(Split-Path $candidate -Leaf)"
                break
            }
        }
    }

    if (-not (Test-Path (Join-Path $outConfig "mqtt-gateway.json"))) {
        $defaultGatewayConfig = @'
{
  "listenAddr": "127.0.0.1:18092",
  "tcpListenAddr": "127.0.0.1:9999",
  "brokers": [
    "tls://112.74.102.10:8883"
  ],
  "brokerUrl": "tls://112.74.102.10:8883",
  "username": "44e2457f1922d118345d93e45854ce94",
  "password": "44e2457f1922d118345d93e45854ce94",
  "topic": "",
  "topicType": "js",
  "exitTopic": "jsExit",
  "requestTimeout": "3s",
  "autoRefresh": "20s",
  "mqttKeepAlive": "30s",
  "mqttPingTimeout": "10s",
  "tlsInsecureSkipVerify": true,
  "rate_limit": {
    "max_requests": 4,
    "time_window": 20
  }
}
'@
        $defaultPath = Join-Path $outConfig "mqtt-gateway.json"
        $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
        [System.IO.File]::WriteAllText($defaultPath, $defaultGatewayConfig, $utf8NoBom)
        Write-Step "✓ Generated default mqtt-gateway.json → config/"
    }

    $activeMqttConfig = Join-Path $outConfig "mqtt-gateway.json"
    $prodMqttConfig = Join-Path $outConfig "mqtt-gateway.prod.json"
    $testMqttConfig = Join-Path $outConfig "mqtt-gateway.test.json"
    if ((Test-Path $activeMqttConfig) -and -not (Test-Path $prodMqttConfig)) {
        Copy-Item -Force $activeMqttConfig $prodMqttConfig
        Write-Step "✓ Created mqtt-gateway.prod.json from active mqtt-gateway.json"
    }
    if ((Test-Path $activeMqttConfig) -and -not (Test-Path $testMqttConfig)) {
        Copy-Item -Force $activeMqttConfig $testMqttConfig
        Write-Step "✓ Created mqtt-gateway.test.json from active mqtt-gateway.json"
    }

	$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
	foreach ($mqttConfigPath in @($activeMqttConfig, $prodMqttConfig, $testMqttConfig)) {
		if (-not (Test-Path $mqttConfigPath)) { continue }
		$mqttConfigJson = Get-Content -Raw -LiteralPath $mqttConfigPath | ConvertFrom-Json
		$mqttConfigJson.PSObject.Properties.Remove("clientId")
		$mqttConfigJson.PSObject.Properties.Remove("deviceId")
		$mqttConfigText = $mqttConfigJson | ConvertTo-Json -Depth 20
		[System.IO.File]::WriteAllText($mqttConfigPath, $mqttConfigText, $utf8NoBom)
		Write-Step "✓ Removed configured MQTT runtime identity: $(Split-Path $mqttConfigPath -Leaf)"
	}

    $environmentConfigPath = Join-Path $outConfig "windows-environments.json"
    $prodBusinessApi = $env:UGREENCONNECT_PROD_BUSINESS_API_BASE_URL
    $prodCtrlApi = $env:UGREENCONNECT_PROD_CTRL_API_BASE_URL
    if ([string]::IsNullOrWhiteSpace($prodBusinessApi)) {
        $prodBusinessApi = ""
    }
    if ([string]::IsNullOrWhiteSpace($prodCtrlApi)) {
        $prodCtrlApi = ""
    }
    $windowsEnvironmentConfig = [ordered]@{
        defaultEnvironment = "test"
        profiles = [ordered]@{
            production = [ordered]@{
                label = "Production"
                businessApiBaseUrl = $prodBusinessApi
                ctrlApiBaseUrl = $prodCtrlApi
                mqttGatewayConfig = "mqtt-gateway.prod.json"
            }
            test = [ordered]@{
                label = "Test"
                businessApiBaseUrl = "http://app.v4.oceanbluecloud.com"
                ctrlApiBaseUrl = "http://ctrl.v4.oceanbluecloud.com"
                mqttGatewayConfig = "mqtt-gateway.test.json"
            }
        }
    }
    $json = $windowsEnvironmentConfig | ConvertTo-Json -Depth 5
    $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
    [System.IO.File]::WriteAllText($environmentConfigPath, $json, $utf8NoBom)
    Write-Step "✓ Generated windows-environments.json → config/"

    if (-not $SkipUi) {
        $uiBinRoot = Join-Path $uiDir "bin"
        $uiPublishCandidate = Get-ChildItem -Path $uiBinRoot -Recurse -Directory -ErrorAction SilentlyContinue |
            Where-Object { $_.FullName -match "\\win-x64\\publish$" } |
            Sort-Object LastWriteTime -Descending |
            Select-Object -First 1

        if ($null -eq $uiPublishCandidate) {
            throw "UI publish directory not found under: $uiBinRoot"
        }

        Write-Step "Copying UI files (full directory structure) to release root..."
        Copy-Item -Path "$($uiPublishCandidate.FullName)\*" -Destination $OutputDir -Recurse -Force
        $legacyUiExe = Join-Path $OutputDir "UgreenConnect.exe"
        $newUiExe = Join-Path $OutputDir "UgreenConnectUI.exe"
        if (Test-Path $legacyUiExe) {
            if (Test-Path $newUiExe) {
                Remove-Item -Force $newUiExe
            }
            Move-Item -Path $legacyUiExe -Destination $newUiExe
            Write-Step "✓ Renamed UgreenConnect.exe -> UgreenConnectUI.exe"
        }
        $uiTotalFiles = (Get-ChildItem $uiPublishCandidate.FullName -Recurse -File).Count
        Write-Step "✓ UI files copied ($uiTotalFiles files, full recursive)"
    }
}

if (-not $SkipInstaller) {
    Require-Path $packageScript "Installer packaging script"
    Write-Step "`nGenerating Windows installer package..."
    & $packageScript -ReleaseDir $OutputDir -PackageDir $PackageDir -ISCCPath $ISCCPath
    if ($LASTEXITCODE -ne 0) {
        throw "package-windows-installer.ps1 failed: $LASTEXITCODE"
    }
}
else {
    Write-Step "`nSkipInstaller specified; installer generation skipped."
}

Write-Step "`n============================================"
Write-Step "✨ Build finished successfully!"
Write-Step "============================================"
Write-Host "`n📦 Output Structure:" -ForegroundColor Green
Write-Host "$OutputDir\" -ForegroundColor White
Get-ChildItem $OutputDir -Directory | ForEach-Object { Write-Host "├── $($_.Name)/" -ForegroundColor Cyan }
Get-ChildItem $OutputDir -File -Filter "*.exe" | ForEach-Object { Write-Host "├── $($_.Name)" -ForegroundColor Green }
Write-Host "├── *.dll ($( (Get-ChildItem $OutputDir -Filter "*.dll").Count ) files)" -ForegroundColor Yellow
Write-Host "├── config/" -ForegroundColor Magenta
Write-Host "│   ├── *.yaml, *.json, *.db (配置+运行时状态)" -ForegroundColor White
Write-Host "└── log/" -ForegroundColor Cyan
Write-Host "    ├── ui.log (UI日志)" -ForegroundColor White
Write-Host "    ├── host.log (Host进程日志)" -ForegroundColor White
Write-Host "    └── core.log (Core进程日志)" -ForegroundColor White
if (-not $SkipInstaller) {
    Write-Host "`n📦 Installer Output:" -ForegroundColor Green
    Write-Host "$PackageDir\" -ForegroundColor White
}
Write-Host ""
