param(
    [string]$LogPath = "C:\Program Files\UgreenConnect\app\runtime\logs\core.log",
    [datetime]$Since = [datetime]::MinValue,
    [string]$OutputPath = ""
)

$ErrorActionPreference = "Stop"

if (-not (Test-Path -LiteralPath $LogPath)) {
    throw "Log file not found: $LogPath"
}

$levels = [ordered]@{
    DEBUG = 0
    INFO  = 0
    WARN  = 0
    ERROR = 0
    FATAL = 0
}
$selectedLines = 0L
$selectedCharacters = 0L
$firstTimestamp = $null
$lastTimestamp = $null

Get-Content -LiteralPath $LogPath | ForEach-Object {
    $line = $_
    if ($line -notmatch '^time=([^ ]+) level=([A-Z]+)') {
        return
    }
    $timestamp = [datetimeoffset]::Parse($Matches[1]).LocalDateTime
    if ($timestamp -lt $Since) {
        return
    }
    $level = $Matches[2]
    if ($levels.Contains($level)) {
        $levels[$level]++
    }
    if ($null -eq $firstTimestamp) {
        $firstTimestamp = $timestamp
    }
    $lastTimestamp = $timestamp
    $selectedLines++
    $selectedCharacters += $line.Length + [Environment]::NewLine.Length
}

$durationSeconds = 0.0
if ($null -ne $firstTimestamp -and $null -ne $lastTimestamp) {
    $durationSeconds = [Math]::Max(0.0, ($lastTimestamp - $firstTimestamp).TotalSeconds)
}
$estimatedBytesPerHour = 0.0
if ($durationSeconds -gt 0) {
    $estimatedBytesPerHour = $selectedCharacters * 3600.0 / $durationSeconds
}

$result = [ordered]@{
    logPath               = (Resolve-Path -LiteralPath $LogPath).Path
    fileBytes             = (Get-Item -LiteralPath $LogPath).Length
    since                 = if ($Since -eq [datetime]::MinValue) { $null } else { $Since.ToString("o") }
    firstTimestamp        = if ($null -eq $firstTimestamp) { $null } else { $firstTimestamp.ToString("o") }
    lastTimestamp         = if ($null -eq $lastTimestamp) { $null } else { $lastTimestamp.ToString("o") }
    durationSeconds       = [Math]::Round($durationSeconds, 3)
    selectedLines         = $selectedLines
    selectedCharacters    = $selectedCharacters
    estimatedBytesPerHour = [Math]::Round($estimatedBytesPerHour, 0)
    levels                = $levels
}

$json = $result | ConvertTo-Json -Depth 5
if ([string]::IsNullOrWhiteSpace($OutputPath)) {
    $json
} else {
    $parent = Split-Path -Parent $OutputPath
    if (-not [string]::IsNullOrWhiteSpace($parent)) {
        New-Item -ItemType Directory -Path $parent -Force | Out-Null
    }
    Set-Content -LiteralPath $OutputPath -Value $json -Encoding utf8
    Write-Host "Log summary written to $OutputPath"
}

