# sing-box launcher: fetch config from server first (fall back to local), check kernel for updates on every start.
# Slim package: sing-box.exe is no longer bundled; downloaded from the server by channel on first start.
Param(
    [string]$YamlPath = "config.yaml"
)

$ErrorActionPreference = "Stop"

# ---------- YAML parsing (no external dependencies) ----------
function Parse-SimpleYaml {
    param ([string]$Path)

    if (-not (Test-Path $Path)) {
        Write-Error "Configuration file not found: $Path"
        exit 1
    }

    $config = @{}
    $lines = Get-Content $Path
    foreach ($line in $lines) {
        $trimmed = $line.Trim()
        if (-not $trimmed -or $trimmed.StartsWith("#")) {
            continue
        }
        if ($trimmed -match '^([a-zA-Z0-9_-]+)\s*:\s*["'']?(.*?)["'']?\s*$') {
            $key = $matches[1].Trim()
            $value = $matches[2].Trim()
            $config[$key] = $value
        }
    }
    return $config
}

function Get-FileSha256([string]$Path) {
    return (Get-FileHash -Path $Path -Algorithm SHA256).Hash.ToLower()
}

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
if (-not $ScriptDir) { $ScriptDir = (Get-Location).Path }
Set-Location $ScriptDir
if (-not (Test-Path $YamlPath)) { $YamlPath = Join-Path $ScriptDir "config.yaml" }

# ---------- 1. Read configuration ----------
Write-Host "[*] Reading configuration from $YamlPath..." -ForegroundColor Cyan
$config = Parse-SimpleYaml -Path $YamlPath

$upstreamUrl = $config["upstream_url"]
$token = $config["token"]
$configFile = if ($config["config_file"]) { $config["config_file"] } else { "config.json" }
$singBoxBin = if ($config["sing_box_bin"]) { $config["sing_box_bin"] } else { "./sing-box.exe" }
$channel = if ($config["channel"]) { $config["channel"] } else { "stable" }
$versionFile = if ($config["version_file"]) { $config["version_file"] } else { "version.json" }

# manifest_url takes precedence if set; otherwise derive the base (scheme://host) from upstream_url.
$manifestUrl = $config["manifest_url"]
if (-not $manifestUrl -and $upstreamUrl) {
    if ($upstreamUrl -match '^(https?://[^/]+)') {
        $manifestUrl = $matches[1] + "/api/singbox/manifest?arch=amd64&platform=windows&channel=$channel"
    }
}

# ---------- 2. Fetch server config to a temp file (do not kill the old process yet) ----------
$configTmp = "$configFile.tmp"
$newConfigReady = $false

if ($upstreamUrl -and $token) {
    if ($upstreamUrl.Contains("?")) {
        $fullUrl = "${upstreamUrl}&token=${token}"
    } else {
        $fullUrl = "${upstreamUrl}?token=${token}"
    }

    Write-Host "[*] Fetching config from upstream..." -ForegroundColor Cyan
    Write-Host "    Target URL: $fullUrl" -ForegroundColor Gray

    try {
        [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12 -bor [Net.SecurityProtocolType]::Tls11

        $headers = @{ "User-Agent" = "sing-box" }
        Invoke-WebRequest -Uri $fullUrl -OutFile $configTmp -Headers $headers -UseBasicParsing -TimeoutSec 20
        Write-Host "[+] Config downloaded to '$configTmp'" -ForegroundColor Green
        $newConfigReady = $true
    } catch {
        Write-Warning "Failed to download configuration from upstream: $_"
    }
} else {
    Write-Warning "Missing 'upstream_url' or 'token' in $YamlPath."
}

if (-not $newConfigReady) {
    if (Test-Path $configFile) {
        Write-Host "[!] Using existing local configuration file '$configFile'." -ForegroundColor Yellow
    } else {
        Write-Error "Failed to get configuration: remote download failed and local '$configFile' does not exist."
        exit 1
    }
}

# ---------- 3. Kernel update check (independent channel, every start) ----------
$kernelUpdated = $false
$localVersion = ""
$localSha = ""
if (Test-Path $versionFile) {
    try {
        $verObj = Get-Content $versionFile -Raw | ConvertFrom-Json
        $localVersion = [string]$verObj.version
        $localSha = ([string]$verObj.sha256).ToLower()
    } catch {
        Write-Warning "Cannot parse '$versionFile', will re-check kernel: $_"
    }
}

if ($manifestUrl) {
    Write-Host "[*] Checking kernel manifest (channel=$channel)..." -ForegroundColor Cyan
    Write-Host "    Manifest URL: $manifestUrl" -ForegroundColor Gray
    try {
        $manifest = Invoke-RestMethod -Uri $manifestUrl -Headers @{ "User-Agent" = "sing-box" } -TimeoutSec 20
        $remoteVersion = [string]$manifest.version
        $remoteSha = ([string]$manifest.sha256).ToLower()
        $downloadUrl = [string]$manifest.download_url
        if ($downloadUrl -notmatch '^https?://') {
            if ($manifestUrl -match '^(https?://[^/]+)') {
                $downloadUrl = $matches[1] + $downloadUrl
            }
        }
        Write-Host "    Local: $localVersion | Remote: $remoteVersion" -ForegroundColor Gray

        $needKernel = $false
        if (-not (Test-Path $singBoxBin)) {
            Write-Host "[!] Kernel binary missing, must download $remoteVersion." -ForegroundColor Yellow
            $needKernel = $true
        } elseif ($remoteVersion -ne $localVersion -or $remoteSha -ne $localSha) {
            $needKernel = $true
        } else {
            # version file matches, but verify the binary itself by sha256
            try {
                $binSha = Get-FileSha256 $singBoxBin
                if ($binSha -ne $remoteSha) { $needKernel = $true }
            } catch {
                $needKernel = $true
            }
        }

        if ($needKernel) {
            $kernelTmp = "$singBoxBin.tmp"
            Write-Host "[*] Downloading kernel $remoteVersion ..." -ForegroundColor Cyan
            Invoke-WebRequest -Uri $downloadUrl -OutFile $kernelTmp -Headers @{ "User-Agent" = "sing-box" } -UseBasicParsing -TimeoutSec 120

            $actualSha = Get-FileSha256 $kernelTmp
            if ($actualSha -ne $remoteSha) {
                Remove-Item $kernelTmp -Force -ErrorAction SilentlyContinue
                Write-Error "Kernel SHA256 mismatch: expected $remoteSha, got $actualSha. Aborted, keeping old kernel."
                exit 1
            }
            Write-Host "[+] Kernel SHA256 verified." -ForegroundColor Green

            # Pre-check the config with the new kernel (new config first, fall back to old config)
            $checkTarget = if ($newConfigReady) { $configTmp } else { $configFile }
            if (Test-Path $checkTarget) {
                & $kernelTmp check -c $checkTarget
                if ($LASTEXITCODE -ne 0) {
                    Remove-Item $kernelTmp -Force -ErrorAction SilentlyContinue
                    Write-Error "New kernel failed 'check -c $checkTarget' (exit $LASTEXITCODE). Aborted, keeping old kernel."
                    exit 1
                }
                Write-Host "[+] New kernel passed 'check -c'." -ForegroundColor Green
            }

            # Only now stop the old process, so a failed check does not affect the running instance
            $procName = [System.IO.Path]::GetFileNameWithoutExtension($singBoxBin)
            if (-not $procName) { $procName = "sing-box" }
            $existing = Get-Process -Name $procName -ErrorAction SilentlyContinue
            if ($existing) {
                Write-Host "[*] Stopping old '$procName' for kernel replace..." -ForegroundColor Yellow
                $existing | Stop-Process -Force -ErrorAction SilentlyContinue
                Start-Sleep -Milliseconds 800
            }

            Move-Item -Path $kernelTmp -Destination $singBoxBin -Force
            $verJson = @{ version = $remoteVersion; sha256 = $remoteSha; channel = $channel } | ConvertTo-Json -Compress
            Set-Content -Path $versionFile -Value $verJson -Encoding UTF8
            $kernelUpdated = $true
            $localVersion = $remoteVersion
            Write-Host "[+] Kernel updated to $remoteVersion." -ForegroundColor Green
        } else {
            Write-Host "[+] Kernel up to date ($localVersion)." -ForegroundColor Green
        }
    } catch {
        Write-Warning "Kernel check failed, keeping current binary: $_"
    }
} else {
    Write-Warning "No manifest_url and cannot derive from upstream_url; skip kernel update."
}

# ---------- 4. Kernel presence fallback ----------
$cmd = Get-Command $singBoxBin -ErrorAction SilentlyContinue
if ((-not $cmd) -and (-not (Test-Path $singBoxBin))) {
    Write-Warning "Executable '$singBoxBin' was not found."
    Write-Warning "Please check 'channel' in $YamlPath or download the kernel manually."
    Write-Host "Press Enter to close this window..." -ForegroundColor Red
    Read-Host | Out-Null
    exit 1
}

# ---------- 5. Config validation (must pass check -c before atomic replace) ----------
$effectiveConfig = if ($newConfigReady) { $configTmp } else { $configFile }
try {
    & $singBoxBin check -c $effectiveConfig
    if ($LASTEXITCODE -ne 0) {
        Write-Error "'sing-box check -c $effectiveConfig' failed (exit $LASTEXITCODE)."
        if ($newConfigReady -and (Test-Path $configFile)) {
            Write-Host "[!] Falling back to local '$configFile'." -ForegroundColor Yellow
            $effectiveConfig = $configFile
            & $singBoxBin check -c $effectiveConfig
            if ($LASTEXITCODE -ne 0) {
                Write-Error "Local config also failed check. Aborted."
                exit 1
            }
            $newConfigReady = $false
        } else {
            exit 1
        }
    }
    Write-Host "[+] Config check passed." -ForegroundColor Green
} catch {
    Write-Error "Config check failed: $($_.Exception.Message)"
    exit 1
}

# ---------- 6. Stop old process + atomically replace config + start ----------
$procName = [System.IO.Path]::GetFileNameWithoutExtension($singBoxBin)
if (-not $procName) { $procName = "sing-box" }

# Old process already stopped during kernel update; stop it now otherwise
$existingProcesses = Get-Process -Name $procName -ErrorAction SilentlyContinue
if ($existingProcesses) {
    Write-Host "[*] Found running instance of '$procName'. Terminating..." -ForegroundColor Yellow
    $existingProcesses | Stop-Process -Force -ErrorAction SilentlyContinue
    Start-Sleep -Milliseconds 500
    Write-Host "[+] Terminated existing '$procName' process(es)." -ForegroundColor Green
}

if ($newConfigReady) {
    Move-Item -Path $configTmp -Destination $configFile -Force
    Write-Host "[+] Config activated: '$configFile'" -ForegroundColor Green
    $effectiveConfig = $configFile
}

Write-Host "[*] Starting sing-box process..." -ForegroundColor Cyan
Write-Host "    Command: $singBoxBin run -c $effectiveConfig (kernel: $localVersion, channel: $channel)" -ForegroundColor Yellow

$exitCode = 0
try {
    & $singBoxBin run -c $effectiveConfig
    $exitCode = $LASTEXITCODE
} catch {
    Write-Error "sing-box failed to start: $($_.Exception.Message)"
    $exitCode = 1
}

if ($exitCode -ne 0) {
    Write-Host "[-] sing-box exited with code $exitCode. Keeping this window for error details..." -ForegroundColor Red
    Read-Host "Press Enter to exit" | Out-Null
    exit $exitCode
}
