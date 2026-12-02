$ErrorActionPreference = 'Stop'
Set-Location (Join-Path $PSScriptRoot '..')

$versionLine = Select-String -Path package.go -Pattern '^const version = "([0-9]+\.[0-9]+\.[0-9]+)"$'
if (-not $versionLine) { throw 'Missing app version in package.go' }
$version = $versionLine.Matches[0].Groups[1].Value
$work = Join-Path ([System.IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
$stage = Join-Path $work 'FruityTrack-Windows'
$runtime = Join-Path $stage 'runtime'
$pythonArchive = Join-Path $work 'python.zip'
New-Item -ItemType Directory -Path $stage | Out-Null
try {
    Invoke-WebRequest -Uri 'https://www.python.org/ftp/python/3.14.10/python-3.14.10-embed-amd64.zip' -OutFile $pythonArchive
    $expectedHash = '90905e64a840557d8c1bc4f5b74db3d7ee85e3ffb217611cac1c7813acea4159'
    if ((Get-FileHash -Algorithm SHA256 $pythonArchive).Hash -ne $expectedHash) {
        throw 'Embedded Python checksum mismatch'
    }
    Expand-Archive -Path $pythonArchive -DestinationPath $runtime
    & (Join-Path $runtime 'python.exe') -c 'import json, zipfile'
    if ($LASTEXITCODE -ne 0) { throw 'Embedded Python failed to start' }

    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    $env:CGO_ENABLED = '0'
    $exe = Join-Path $stage 'FruityTrack.exe'
    go build -trimpath -ldflags '-s -w -H=windowsgui' -o $exe .
    if ($LASTEXITCODE -ne 0) { throw 'Windows build failed' }

    Copy-Item LICENSE, README.md, bridge/device_FL_Multitack.py -Destination $stage
    $licenseDir = Join-Path $stage 'licenses'
    New-Item -ItemType Directory -Path $licenseDir | Out-Null
    $modules = @{
        'github.com/jchv/go-webview2'  = 'go-webview2.txt'
        'github.com/jchv/go-winloader' = 'go-winloader.txt'
        'golang.org/x/sys'             = 'x-sys.txt'
    }
    foreach ($module in $modules.Keys) {
        $moduleDir = go list -m -f '{{.Dir}}' $module
        if ($LASTEXITCODE -ne 0 -or -not $moduleDir) { throw "Cannot find module $module" }
        Copy-Item (Join-Path $moduleDir 'LICENSE') (Join-Path $licenseDir $modules[$module])
    }

    $archive = Join-Path $work "FruityTrack-$version-Windows-x64.zip"
    Compress-Archive -Path $stage -DestinationPath $archive
    New-Item -ItemType Directory -Path dist -Force | Out-Null
    Move-Item $archive dist -Force
} finally {
    Remove-Item -LiteralPath $work -Recurse -Force
}
