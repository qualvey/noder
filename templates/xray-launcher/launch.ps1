# xray launcher: fetch config from server first (fall back to local), check kernel for updates on every start.
# Slim package: xray.exe is no longer bundled; downloaded from the server by channel on first start.
Param(
    [string]$JsonPath = "config.json"
)

$ErrorActionPreference = "Stop"

function Get-ConfigValue {
    param ([string]$Path, [string]$Key)
    if (-not (Test-Path $Path)) { return $null }
    foreach ($line in (Get-Content $Path)) {
        $t = $line.Trim()
        if (-not $t -or $t.StartsWith("#") -or $t.StartsWith("{") -or $t.StartsWith("}")) { continue }
        if ($t -match ('"' + $Key + '"\s*:\s*"([^"]+)"')) { return $Matches[1] }
    }
    return $null
}

$xrayBin = Join-Path $PSScriptRoot "xray.exe"
$versionFile = Join-Path $PSScriptRoot "version.json"
$channel = Get-ConfigValue $JsonPath "channel"
if (-not $channel) { $channel = "stable" }
$upstream = Get-ConfigValue $JsonPath "upstream_url"
$token = Get-ConfigValue $JsonPath "token"

# ---------- Kernel update check (independent channel, every start) ----------
$manifestUrl = $null
if ($upstream) {
    $base = $upstream.TrimEnd("/")
    $base = $base -replace "/sub$", ""
    $manifestUrl = "$base/api/xray/manifest?arch=amd64&platform=windows&channel=$channel"
}
$kernelUpdated = $false
if ($manifestUrl) {
    try {
        Write-Host "[*] Checking xray kernel manifest (channel=$channel)..." -ForegroundColor Cyan
        $manifest = Invoke-RestMethod -Uri $manifestUrl -UseBasicParsing -TimeoutSec 30
        $remoteVersion = [string]$manifest.version
        $remoteSha = [string]$manifest.sha256
        $downloadUrl = $null
        if ($manifest.download_url) {
            $dl = [string]$manifest.download_url
            if ($dl.StartsWith("/")) {
                $origin = ([uri]$manifestUrl).GetLeftPart([System.UriPartial]::Authority)
                $downloadUrl = "$origin$dl"
            } else { $downloadUrl = $dl }
        }
        $localVersion = ""
        if (Test-Path $versionFile) {
            try { $localVersion = ((Get-Content $versionFile -Raw) | ConvertFrom-Json).version } catch { $localVersion = "" }
        }
        if ($remoteVersion -and $remoteVersion -ne $localVersion) {
            if (-not $downloadUrl) { throw "manifest missing download_url" }
            $kernelTmp = "$xrayBin.tmp"
            Write-Host "[*] Downloading xray kernel $remoteVersion ..." -ForegroundColor Cyan
            Invoke-WebRequest -Uri $downloadUrl -OutFile $kernelTmp -UseBasicParsing -TimeoutSec 120
            $actualSha = (Get-FileHash $kernelTmp -Algorithm SHA256).Hash.ToLower()
            if ($actualSha -ne $remoteSha.ToLower()) {
                Remove-Item $kernelTmp -Force -ErrorAction SilentlyContinue
                Write-Error "Xray kernel SHA256 mismatch: expected $remoteSha, got $actualSha."
            }
            Move-Item -Path $kernelTmp -Destination $xrayBin -Force
            $kernelUpdated = $true
            Write-Host "[+] xray kernel updated to $remoteVersion." -ForegroundColor Green
        } else {
            Write-Host "[=] xray kernel up to date ($localVersion)." -ForegroundColor DarkGray
        }
    } catch {
        Write-Warning "Kernel update check failed: $_ (continue with local kernel)"
    }
} else {
    Write-Warning "No manifest_url and cannot derive from upstream_url; skip kernel update."
}

if (-not (Test-Path $xrayBin)) {
    Write-Error "xray.exe not found. Please check 'channel' in config or download the kernel manually."
    exit 1
}

Write-Host "    Command: $xrayBin run -c config.json (channel: $channel)" -ForegroundColor Yellow
& $xrayBin run -c (Join-Path $PSScriptRoot "config.json")
