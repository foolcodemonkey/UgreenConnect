param(
    [ValidateSet("idle", "tcp-single", "tcp-32", "udp-dns", "quic", "mixed")]
    [string]$Scenario = "mixed",
    [ValidateRange(5, 300)]
    [int]$Seconds = 30,
    [string]$GoogleUrl = "https://www.google.com/generate_204",
    [string]$HongKongUrl = "https://www.gov.hk/",
    [string]$DirectUrl = "https://www.zhihu.com/",
    [string]$DnsServer = "127.0.0.1",
    [ValidateRange(1, 65535)]
    [int]$DnsPort = 1053,
    [string]$DnsName = "www.google.com",
    [string]$OutputPath = ""
)

$ErrorActionPreference = "Stop"
$curl = (Get-Command curl.exe -ErrorAction Stop).Source
$startedAt = Get-Date
$deadline = $startedAt.AddSeconds($Seconds)
$results = [System.Collections.Concurrent.ConcurrentBag[object]]::new()

function Invoke-HttpLoop([string]$Url, [datetime]$Until, [string[]]$ExtraArgs = @()) {
    $success = 0
    $failed = 0
    while ((Get-Date) -lt $Until) {
        & $curl -sS --max-time 10 --output NUL @ExtraArgs $Url
        if ($LASTEXITCODE -eq 0) {
            $success++
        } else {
            $failed++
        }
    }
    return [pscustomobject]@{ target = $Url; success = $success; failed = $failed }
}

function Start-HttpWorkers([string[]]$Urls, [int]$WorkerCount, [datetime]$Until, [string[]]$ExtraArgs = @()) {
    $jobs = @()
    for ($index = 0; $index -lt $WorkerCount; $index++) {
        $url = $Urls[$index % $Urls.Count]
        $jobs += Start-Job -ScriptBlock {
            param($CurlPath, $Target, $Deadline, $Arguments)
            $success = 0
            $failed = 0
            while ((Get-Date) -lt $Deadline) {
                & $CurlPath -sS --max-time 10 --output NUL @Arguments $Target
                if ($LASTEXITCODE -eq 0) { $success++ } else { $failed++ }
            }
            [pscustomobject]@{ target = $Target; success = $success; failed = $failed }
        } -ArgumentList $curl, $url, $Until, $ExtraArgs
    }
    try {
        Wait-Job -Job $jobs | Out-Null
        return @($jobs | Receive-Job)
    } finally {
        $jobs | Remove-Job -Force -ErrorAction SilentlyContinue
    }
}

function New-DnsQuery([string]$Name) {
    $query = [System.Collections.Generic.List[byte]]::new()
    $transaction = Get-Random -Minimum 1 -Maximum 65535
    $query.Add([byte](($transaction -shr 8) -band 0xff))
    $query.Add([byte]($transaction -band 0xff))
    $query.AddRange([byte[]](0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00))
    foreach ($label in $Name.TrimEnd('.').Split('.')) {
        $bytes = [Text.Encoding]::ASCII.GetBytes($label)
        $query.Add([byte]$bytes.Length)
        $query.AddRange($bytes)
    }
    $query.AddRange([byte[]](0x00, 0x00, 0x01, 0x00, 0x01))
    return $query.ToArray()
}

function Invoke-DnsLoop([string]$Server, [int]$Port, [string]$Name, [datetime]$Until) {
    $success = 0
    $failed = 0
    $client = [Net.Sockets.UdpClient]::new()
    try {
        $client.Client.ReceiveTimeout = 3000
        $client.Connect($Server, $Port)
        while ((Get-Date) -lt $Until) {
            $query = New-DnsQuery $Name
            try {
                [void]$client.Send($query, $query.Length)
                $remote = [Net.IPEndPoint]::new([Net.IPAddress]::Any, 0)
                $response = $client.Receive([ref]$remote)
                if ($response.Length -ge 12) { $success++ } else { $failed++ }
            } catch {
                $failed++
            }
        }
    } finally {
        $client.Dispose()
    }
    return [pscustomobject]@{ target = "udp://${Server}:${Port}/${Name}"; success = $success; failed = $failed }
}

switch ($Scenario) {
    "idle" {
        Start-Sleep -Seconds $Seconds
    }
    "tcp-single" {
        $results.Add((Invoke-HttpLoop $GoogleUrl $deadline))
    }
    "tcp-32" {
        foreach ($result in (Start-HttpWorkers @($GoogleUrl) 32 $deadline)) {
            $results.Add($result)
        }
    }
    "udp-dns" {
        $results.Add((Invoke-DnsLoop $DnsServer $DnsPort $DnsName $deadline))
    }
    "quic" {
        $curlFeatures = (& $curl --version) -join " "
        if ($curlFeatures -notmatch "HTTP3") {
            throw "curl.exe does not advertise HTTP3 support; install an HTTP/3-capable curl for the QUIC workload"
        }
        $results.Add((Invoke-HttpLoop $GoogleUrl $deadline @("--http3-only")))
    }
    "mixed" {
        foreach ($result in (Start-HttpWorkers @($GoogleUrl, $HongKongUrl, $DirectUrl) 12 $deadline)) {
            $results.Add($result)
        }
    }
}

$finishedAt = Get-Date
$summary = [ordered]@{
    scenario   = $Scenario
    startedAt  = $startedAt.ToString("o")
    finishedAt = $finishedAt.ToString("o")
    elapsedMs  = [math]::Round(($finishedAt - $startedAt).TotalMilliseconds)
    parameters = [ordered]@{
        seconds      = $Seconds
        googleUrl    = $GoogleUrl
        hongKongUrl  = $HongKongUrl
        directUrl    = $DirectUrl
        dnsServer    = $DnsServer
        dnsPort      = $DnsPort
        dnsName      = $DnsName
    }
    results = @($results)
}

if (-not [string]::IsNullOrWhiteSpace($OutputPath)) {
    $parent = Split-Path -Parent $OutputPath
    if (-not [string]::IsNullOrWhiteSpace($parent)) {
        New-Item -ItemType Directory -Path $parent -Force | Out-Null
    }
    $summary | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath $OutputPath -Encoding utf8
}
$summary | ConvertTo-Json -Depth 6
