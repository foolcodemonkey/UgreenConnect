param(
    [int]$Seconds = 30,
    [string]$PipeName = "",
    [string]$RuntimeDir = "C:\Program Files\UgreenConnect\app\runtime",
    [string]$CorePath = "C:\Program Files\UgreenConnect\UgreenConnectCore.exe",
    [string]$Secret = "",
    [string]$OutputDir = ""
)

$ErrorActionPreference = "Stop"

if ($Seconds -lt 5 -or $Seconds -gt 300) {
    throw "Seconds must be between 5 and 300"
}

function Find-ByteSequence([byte[]]$Data, [byte[]]$Needle, [int]$Start) {
    for ($i = $Start; $i -le $Data.Length - $Needle.Length; $i++) {
        $matched = $true
        for ($j = 0; $j -lt $Needle.Length; $j++) {
            if ($Data[$i + $j] -ne $Needle[$j]) {
                $matched = $false
                break
            }
        }
        if ($matched) {
            return $i
        }
    }
    return -1
}

function Decode-ChunkedBody([byte[]]$Data, [int]$Start) {
    $crlf = [byte[]](13, 10)
    $position = $Start
    $output = [System.IO.MemoryStream]::new()
    try {
        while ($position -lt $Data.Length) {
            $lineEnd = Find-ByteSequence $Data $crlf $position
            if ($lineEnd -lt 0) {
                throw "Invalid chunked response: missing chunk-size terminator"
            }
            $line = [Text.Encoding]::ASCII.GetString($Data, $position, $lineEnd - $position)
            $hex = ($line -split ';', 2)[0].Trim()
            $length = [Convert]::ToInt32($hex, 16)
            $position = $lineEnd + 2
            if ($length -eq 0) {
                break
            }
            if ($position + $length -gt $Data.Length) {
                throw "Invalid chunked response: chunk exceeds response length"
            }
            $output.Write($Data, $position, $length)
            $position += $length + 2
        }
        return $output.ToArray()
    } finally {
        $output.Dispose()
    }
}

function Invoke-NamedPipeHttp([string]$Name, [string]$Path, [string]$BearerToken = "") {
    $client = [System.IO.Pipes.NamedPipeClientStream]::new(
        ".",
        $Name,
        [System.IO.Pipes.PipeDirection]::InOut,
        [System.IO.Pipes.PipeOptions]::None
    )
    try {
        $client.Connect(5000)
        $authorization = ""
        if (-not [string]::IsNullOrWhiteSpace($BearerToken)) {
            $authorization = "Authorization: Bearer $BearerToken`r`n"
        }
        $request = [Text.Encoding]::ASCII.GetBytes("GET $Path HTTP/1.1`r`nHost: localhost`r`n${authorization}Connection: close`r`n`r`n")
        $client.Write($request, 0, $request.Length)
        $client.Flush()

        $response = [System.IO.MemoryStream]::new()
        try {
            $buffer = New-Object byte[] 65536
            while (($read = $client.Read($buffer, 0, $buffer.Length)) -gt 0) {
                $response.Write($buffer, 0, $read)
            }
            $raw = $response.ToArray()
        } finally {
            $response.Dispose()
        }
    } finally {
        $client.Dispose()
    }

    $separator = [byte[]](13, 10, 13, 10)
    $headerEnd = Find-ByteSequence $raw $separator 0
    if ($headerEnd -lt 0) {
        throw "Invalid HTTP response from pipe $Name"
    }
    $headerText = [Text.Encoding]::ASCII.GetString($raw, 0, $headerEnd)
    $statusLine = ($headerText -split "`r`n", 2)[0]
    if ($statusLine -notmatch '^HTTP/\d\.\d\s+(\d+)') {
        throw "Invalid HTTP status from pipe: $statusLine"
    }
    $statusCode = [int]$Matches[1]
    $bodyStart = $headerEnd + 4
    if ($headerText -match '(?im)^Transfer-Encoding:\s*chunked\s*$') {
        $body = Decode-ChunkedBody $raw $bodyStart
    } else {
        $length = $raw.Length - $bodyStart
        $body = New-Object byte[] $length
        [Array]::Copy($raw, $bodyStart, $body, 0, $length)
    }
    if ($statusCode -lt 200 -or $statusCode -ge 300) {
        $message = [Text.Encoding]::UTF8.GetString($body)
        throw "Pipe HTTP $Path failed: status=$statusCode body=$message"
    }
    return ,$body
}

if ([string]::IsNullOrWhiteSpace($PipeName)) {
    $hostProcess = Get-Process -Name UgreenConnectHost -ErrorAction SilentlyContinue |
        Sort-Object StartTime -Descending |
        Select-Object -First 1
    if ($null -eq $hostProcess) {
        throw "UgreenConnectHost is not running; connect first or pass -PipeName"
    }
    $PipeName = "mihomo-host-$($hostProcess.Id)"
}

if ([string]::IsNullOrWhiteSpace($OutputDir)) {
    $stamp = Get-Date -Format "yyyyMMdd-HHmmss"
    $OutputDir = Join-Path $PSScriptRoot "output\profiles\flow-l3-$stamp"
}
New-Item -ItemType Directory -Path $OutputDir -Force | Out-Null

$registryLevel = ""
try {
    $registryLevel = (Get-ItemProperty -LiteralPath "Registry::HKEY_LOCAL_MACHINE\SOFTWARE\UgreenConnect" -Name LogLevel).LogLevel
} catch {
    $registryLevel = "<missing>"
}

$runtimeBody = Invoke-NamedPipeHttp $PipeName "/runtime/glx" $Secret
[System.IO.File]::WriteAllBytes((Join-Path $OutputDir "runtime-glx.json"), $runtimeBody)
$runtime = [Text.Encoding]::UTF8.GetString($runtimeBody) | ConvertFrom-Json

$profiles = [ordered]@{
    cpu    = "/debug/pprof/profile?seconds=$Seconds"
    heap   = "/debug/pprof/heap"
    allocs = "/debug/pprof/allocs"
    mutex  = "/debug/pprof/mutex"
    block  = "/debug/pprof/block"
}

foreach ($entry in $profiles.GetEnumerator()) {
    Write-Host "Capturing $($entry.Key) profile from $PipeName ..."
    $body = Invoke-NamedPipeHttp $PipeName $entry.Value $Secret
    [System.IO.File]::WriteAllBytes((Join-Path $OutputDir "$($entry.Key).pprof"), $body)
}

$configPath = Join-Path $RuntimeDir "core-config.generated.yaml"
$metadata = [ordered]@{
    capturedAt        = (Get-Date).ToString("o")
    seconds           = $Seconds
    pipeName          = $PipeName
    registryLogLevel  = $registryLevel
    corePath          = $CorePath
    coreSha256        = if (Test-Path -LiteralPath $CorePath) { (Get-FileHash -Algorithm SHA256 -LiteralPath $CorePath).Hash } else { $null }
    configPath        = $configPath
    configSha256      = if (Test-Path -LiteralPath $configPath) { (Get-FileHash -Algorithm SHA256 -LiteralPath $configPath).Hash } else { $null }
    runtimePhase      = $runtime.phase
    networkGeneration = $runtime.networkGeneration
    physicalEgress    = $runtime.physicalEgress
    flowL3            = $runtime.flowL3
}
$metadata | ConvertTo-Json -Depth 10 | Set-Content -LiteralPath (Join-Path $OutputDir "metadata.json") -Encoding utf8

Write-Host "Profiles written to $OutputDir"
