param(
    [string]$ReleaseDir = "",
    [string]$PackageDir = "",
    [string]$VersionFile = "",
    [string]$InstallerScript = "",
    [string]$VersionIncludeFile = "",
    [string]$ISCCPath = "",
    [ValidateSet("debug", "info", "warning", "error", "silent")]
    [string]$DefaultLogLevel = "info"
)

$ErrorActionPreference = "Stop"

function Write-Step([string]$Message) {
    Write-Host "[package-installer] $Message" -ForegroundColor Cyan
}

function Require-Path([string]$Path, [string]$Label) {
    if (-not (Test-Path $Path)) {
        throw "$Label not found: $Path"
    }
}

function Resolve-FullPath([string]$PathValue) {
    return [System.IO.Path]::GetFullPath($PathValue)
}

function Resolve-ISCC([string]$PreferredPath) {
    $candidates = [System.Collections.Generic.List[string]]::new()

    if (-not [string]::IsNullOrWhiteSpace($PreferredPath)) {
        $candidates.Add($PreferredPath)
    }

    try {
        $whereResults = & where.exe iscc.exe 2>$null
        foreach ($item in $whereResults) {
            if (-not [string]::IsNullOrWhiteSpace($item)) {
                $candidates.Add($item.Trim())
            }
        }
    }
    catch {
    }

    $commonCandidates = @(
        "${env:ProgramFiles(x86)}\Inno Setup 6\ISCC.exe",
        "$env:ProgramFiles\Inno Setup 6\ISCC.exe",
        "C:\Program Files (x86)\Inno Setup 6\ISCC.exe",
        "D:\workspace\20260331\ObeInspect\ISCC.exe"
    )
    foreach ($candidate in $commonCandidates) {
        if (-not [string]::IsNullOrWhiteSpace($candidate)) {
            $candidates.Add($candidate)
        }
    }

    $searchRoots = @(
        "D:\workspace\20260331\ObeInspect"
    )
    foreach ($root in $searchRoots) {
        if (-not (Test-Path $root)) {
            continue
        }

        $match = Get-ChildItem -Path $root -Recurse -File -ErrorAction SilentlyContinue |
            Where-Object { $_.Name -ieq "ISCC.exe" } |
            Select-Object -First 1
        if ($null -ne $match) {
            $candidates.Add($match.FullName)
        }
    }

    foreach ($candidate in $candidates) {
        if ([string]::IsNullOrWhiteSpace($candidate)) {
            continue
        }

        $resolved = Resolve-FullPath $candidate
        if (Test-Path $resolved) {
            return $resolved
        }
    }

    throw "ISCC.exe not found. Please install Inno Setup 6, add ISCC.exe to PATH, or pass -ISCCPath."
}

function Get-NextVersion([string]$PathValue) {
    $raw = "1.0.0.0"
    if (Test-Path $PathValue) {
        $raw = (Get-Content -Path $PathValue -Raw).Trim()
    }

    if ($raw.StartsWith("v", [System.StringComparison]::OrdinalIgnoreCase)) {
        $raw = $raw.Substring(1)
    }

    $parts = $raw.Split(".", [System.StringSplitOptions]::RemoveEmptyEntries)
    if ($parts.Count -lt 3 -or $parts.Count -gt 4) {
        throw "Invalid version format in ${PathValue}: $raw"
    }

    while ($parts.Count -lt 4) {
        $parts += "0"
    }

    $numbers = @()
    foreach ($part in $parts) {
        $parsed = 0
        if (-not [int]::TryParse($part, [ref]$parsed)) {
            throw "Invalid version segment '$part' in $PathValue"
        }
        $numbers += $parsed
    }

    $numbers[3] += 1
    return ($numbers -join ".")
}

function Write-VersionArtifacts([string]$Version, [string]$VersionFilePath, [string]$VersionIncludePath) {
    Set-Content -Path $VersionFilePath -Value $Version -Encoding ascii
    Set-Content -Path $VersionIncludePath -Value "#define MyAppVersion `"$Version`"" -Encoding ascii
}

function Reset-Directory([string]$PathValue) {
    if (Test-Path $PathValue) {
        Remove-Item -Path $PathValue -Recurse -Force
    }
    New-Item -ItemType Directory -Path $PathValue -Force | Out-Null
}

function Copy-RootWhitelist([string]$SourceDir, [string]$DestinationDir) {
    $allowedExtensions = @(".exe", ".dll", ".json", ".pri", ".winmd")
    $allowedSuffixes = @(".deps.json", ".runtimeconfig.json")

    Get-ChildItem -Path $SourceDir -File | ForEach-Object {
        $name = $_.Name
        $extensionAllowed = $allowedExtensions -contains $_.Extension.ToLowerInvariant()
        $suffixAllowed = $false
        foreach ($suffix in $allowedSuffixes) {
            if ($name.EndsWith($suffix, [System.StringComparison]::OrdinalIgnoreCase)) {
                $suffixAllowed = $true
                break
            }
        }

        if ($extensionAllowed -or $suffixAllowed) {
            Copy-Item -Path $_.FullName -Destination (Join-Path $DestinationDir $name) -Force
        }
    }
}

function Copy-DirectoryIfExists([string]$SourceDir, [string]$DestinationDir) {
    if (-not (Test-Path $SourceDir)) {
        return
    }
    Copy-Item -Path $SourceDir -Destination $DestinationDir -Recurse -Force
}

function Copy-ConfigWhitelist([string]$ConfigDir, [string]$DestinationConfigDir) {
    if (-not (Test-Path $ConfigDir)) {
        throw "Config directory not found: $ConfigDir"
    }

    New-Item -ItemType Directory -Path $DestinationConfigDir -Force | Out-Null

    $allowedConfigFiles = @(
        "config.yaml",
        "geoip.metadb",
        "mqtt-gateway.json",
        "mqtt-gateway.prod.json",
        "mqtt-gateway.test.json",
        "windows-environments.json"
    )

    foreach ($fileName in $allowedConfigFiles) {
        $sourcePath = Join-Path $ConfigDir $fileName
        if (Test-Path $sourcePath) {
            Copy-Item -Path $sourcePath -Destination (Join-Path $DestinationConfigDir $fileName) -Force
        }
    }
}

function Copy-ResourceDirectories([string]$SourceDir, [string]$DestinationDir) {
    Get-ChildItem -Path $SourceDir -Directory | ForEach-Object {
        $dirName = $_.Name
        if ($dirName -in @("Assets", "Microsoft.UI.Xaml", "config", "log", "logs", ".installer-staging")) {
            return
        }

        $hasMui = Get-ChildItem -Path $_.FullName -Recurse -File -Filter "*.mui" -ErrorAction SilentlyContinue | Select-Object -First 1
        if ($null -ne $hasMui) {
            Copy-Item -Path $_.FullName -Destination $DestinationDir -Recurse -Force
        }
    }
}

function Invoke-ISCCCompile([string]$ExecutablePath, [string]$StagingDirPath, [string]$OutputDirPath, [string]$InstallerScriptPath, [string]$InstallerDefaultLogLevel) {
    $stdoutPath = [System.IO.Path]::GetTempFileName()
    $stderrPath = [System.IO.Path]::GetTempFileName()
    try {
        $arguments = @(
            "/Q",
            "/DStagingDir=$StagingDirPath",
            "/DPackageDir=$OutputDirPath",
            "/DDefaultLogLevel=$InstallerDefaultLogLevel",
            $InstallerScriptPath
        )
        $proc = Start-Process -FilePath $ExecutablePath `
            -ArgumentList $arguments `
            -PassThru `
            -Wait `
            -RedirectStandardOutput $stdoutPath `
            -RedirectStandardError $stderrPath
        if ($proc.ExitCode -ne 0) {
            $stdout = ""
            $stderr = ""
            if (Test-Path $stdoutPath) {
                $stdout = (Get-Content -Path $stdoutPath -Raw -ErrorAction SilentlyContinue).Trim()
            }
            if (Test-Path $stderrPath) {
                $stderr = (Get-Content -Path $stderrPath -Raw -ErrorAction SilentlyContinue).Trim()
            }
            throw "Inno Setup packaging failed with exit code $($proc.ExitCode). stdout=$stdout stderr=$stderr"
        }
    }
    finally {
        Remove-Item -Force $stdoutPath -ErrorAction SilentlyContinue
        Remove-Item -Force $stderrPath -ErrorAction SilentlyContinue
    }
}

$scriptRoot = Split-Path -Parent $MyInvocation.MyCommand.Path

if ([string]::IsNullOrWhiteSpace($ReleaseDir)) {
    $ReleaseDir = Join-Path $scriptRoot "output\release\windows"
}
if ([string]::IsNullOrWhiteSpace($PackageDir)) {
    $PackageDir = Join-Path $scriptRoot "package"
}
if ([string]::IsNullOrWhiteSpace($VersionFile)) {
    $VersionFile = Join-Path $scriptRoot "version.txt"
}
if ([string]::IsNullOrWhiteSpace($InstallerScript)) {
    $InstallerScript = Join-Path $scriptRoot "installer\UgreenConnect.iss"
}
if ([string]::IsNullOrWhiteSpace($VersionIncludeFile)) {
    $VersionIncludeFile = Join-Path $scriptRoot "installer\version.iss.inc"
}

$ReleaseDir = Resolve-FullPath $ReleaseDir
$PackageDir = Resolve-FullPath $PackageDir
$VersionFile = Resolve-FullPath $VersionFile
$InstallerScript = Resolve-FullPath $InstallerScript
$VersionIncludeFile = Resolve-FullPath $VersionIncludeFile
$stagingDir = Join-Path $ReleaseDir ".installer-staging"
$configDir = Join-Path $ReleaseDir "config"
$compileOutputDir = Join-Path $PackageDir ".compile-tmp"

Write-Step "Using ReleaseDir: $ReleaseDir"
Write-Step "Using PackageDir: $PackageDir"
Write-Step "Using StagingDir: $stagingDir"
Write-Step "Using CompileOutputDir: $compileOutputDir"

Require-Path $ReleaseDir "ReleaseDir"
Require-Path $InstallerScript "Installer script"
Require-Path (Join-Path $ReleaseDir "UgreenConnectUI.exe") "UgreenConnectUI.exe"
Require-Path (Join-Path $ReleaseDir "UgreenConnectHost.exe") "UgreenConnectHost.exe"
Require-Path (Join-Path $ReleaseDir "UgreenConnectCore.exe") "UgreenConnectCore.exe"

$resolvedISCC = Resolve-ISCC $ISCCPath
Write-Step "Using ISCC: $resolvedISCC"

$nextVersion = Get-NextVersion $VersionFile
Write-VersionArtifacts -Version $nextVersion -VersionFilePath $VersionFile -VersionIncludePath $VersionIncludeFile
Write-Step "Using Version: $nextVersion"

Reset-Directory $stagingDir
Reset-Directory $PackageDir
Reset-Directory $compileOutputDir

Copy-RootWhitelist -SourceDir $ReleaseDir -DestinationDir $stagingDir
Copy-DirectoryIfExists -SourceDir (Join-Path $ReleaseDir "Assets") -DestinationDir $stagingDir
Copy-DirectoryIfExists -SourceDir (Join-Path $ReleaseDir "Microsoft.UI.Xaml") -DestinationDir $stagingDir
Copy-ConfigWhitelist -ConfigDir $configDir -DestinationConfigDir (Join-Path $stagingDir "config")
Copy-ResourceDirectories -SourceDir $ReleaseDir -DestinationDir $stagingDir

Invoke-ISCCCompile -ExecutablePath $resolvedISCC -StagingDirPath $stagingDir -OutputDirPath $compileOutputDir -InstallerScriptPath $InstallerScript -InstallerDefaultLogLevel $DefaultLogLevel

$compiledInstallerExe = Join-Path $compileOutputDir "UgreenConnect_Setup_$nextVersion.exe"
$installerExe = Join-Path $PackageDir "UgreenConnect_Setup_$nextVersion.exe"
if (-not (Test-Path $compiledInstallerExe)) {
    throw "Expected compiled installer not found: $compiledInstallerExe"
}

$existingInstallers = Get-ChildItem -Path $PackageDir -File -Filter "UgreenConnect_Setup_*.exe" -ErrorAction SilentlyContinue
foreach ($existingInstaller in $existingInstallers) {
    if ($existingInstaller.FullName -ne $installerExe) {
        Remove-Item -Force $existingInstaller.FullName -ErrorAction SilentlyContinue
    }
}

if (Test-Path $installerExe) {
    Remove-Item -Force $installerExe
}
Move-Item -Path $compiledInstallerExe -Destination $installerExe

$installerExe = Join-Path $PackageDir "UgreenConnect_Setup_$nextVersion.exe"
Write-Step "Installer Output: $installerExe"
if (-not (Test-Path $installerExe)) {
    throw "Expected installer not found: $installerExe"
}

if (Test-Path $compileOutputDir) {
    Remove-Item -Path $compileOutputDir -Recurse -Force -ErrorAction SilentlyContinue
}
