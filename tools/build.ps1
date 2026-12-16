# SPDX-License-Identifier: GPL-3.0-only
$ErrorActionPreference = 'Stop'
if ($env:OS -ne 'Windows_NT') { throw 'Use a Windows x64 build host.' }
$root = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
$dist = Join-Path $root 'dist'
$name = 'autodl-windows-x64'
$bin = Join-Path $dist $name
$stamp = [Guid]::NewGuid().ToString('N')
$stage = Join-Path $root "build\package-$stamp"
$tree = Join-Path $stage $name
$exe = Join-Path $tree 'autodl.exe'
$utf8 = [Text.UTF8Encoding]::new($false)
$save = @{}
foreach ($key in 'GOOS','GOARCH','CGO_ENABLED','GOWORK','AUTODL_TEST_EXE') {
    $save[$key] = [Environment]::GetEnvironmentVariable($key,'Process')
}
Push-Location -LiteralPath $root
try {
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    $env:CGO_ENABLED = '0'
    $env:GOWORK = 'off'
    foreach ($dir in $tree,$dist) {
        New-Item -ItemType Directory -Path $dir -Force | Out-Null
    }
    go mod verify
    if ($LASTEXITCODE) { throw 'Module integrity failed' }
    go vet ./...
    if ($LASTEXITCODE) { throw 'Go vet failed' }
    go build -trimpath -buildvcs=false -ldflags '-s -w' -o $exe .
    if ($LASTEXITCODE) { throw 'Go build failed' }
    $env:AUTODL_TEST_EXE = $exe
    go test -count=1 -cover -v ./...
    if ($LASTEXITCODE) { throw 'Tests failed' }

    foreach ($doc in 'README.md','LICENSE') {
        Copy-Item -LiteralPath (Join-Path $root $doc) -Destination $tree
    }
    $licenses = [Text.StringBuilder]::new()
    $goRoot = go env GOROOT
    [void]$licenses.AppendLine((go version))
    [void]$licenses.AppendLine([IO.File]::ReadAllText((Join-Path $goRoot 'LICENSE')))
    $modules = go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}{{end}}' . | Sort-Object -Unique
    if ($LASTEXITCODE -or !$modules) { throw 'Cannot read dependencies' }
    foreach ($m in $modules) {
        if (!$m.Trim()) { continue }
        $path,$version,$dir = $m.Split('|')
        $license = Get-ChildItem -LiteralPath $dir -File | Where-Object { $_.Name -in @('LICENSE','LICENSE.txt','LICENSE.md') } | Select-Object -First 1
        if (!$license) { throw "Missing license for $path" }
        [void]$licenses.AppendLine("----- $path $version -----")
        [void]$licenses.AppendLine([IO.File]::ReadAllText($license.FullName))
    }
    [IO.File]::WriteAllText((Join-Path $tree 'THIRD_PARTY_NOTICES.txt'),$licenses.ToString(),$utf8)
    $archive = Join-Path $stage "$name.zip"
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    [IO.Compression.ZipFile]::CreateFromDirectory($tree,$archive,[IO.Compression.CompressionLevel]::Optimal,$true)
    $unpack = Join-Path $stage 'verify files'
    [IO.Compression.ZipFile]::ExtractToDirectory($archive,$unpack)
    $files = @('autodl.exe','README.md','LICENSE','THIRD_PARTY_NOTICES.txt')
    $check = Join-Path $unpack $name
    if ((Get-ChildItem -LiteralPath $check -Force).Count -ne $files.Count) {throw 'Invalid archive content'}
    foreach ($file in $files) {
        if ((Get-FileHash -LiteralPath (Join-Path $tree $file)).Hash -ne (Get-FileHash -LiteralPath (Join-Path $check $file)).Hash) {throw "Mismatch in $file"}
    }
    $env:AUTODL_TEST_EXE = Join-Path $check 'autodl.exe'
    go test -run '^TestPackagedCLI$' -count=1 .
    if ($LASTEXITCODE) { throw 'Extracted executable failed' }
    New-Item -Path $bin -ItemType Directory -Force | Out-Null
    foreach ($file in $files) { Copy-Item -LiteralPath (Join-Path $tree $file) -Destination $bin -Force }
    Copy-Item -LiteralPath $archive -Destination $dist -Force
    $sha = foreach ($file in "$name.zip","$name/autodl.exe") {
        $hash=(Get-FileHash -LiteralPath (Join-Path $dist $file) -Algorithm SHA256).Hash.ToLowerInvariant()
        "$hash  $file"
    }
    [IO.File]::WriteAllLines((Join-Path $dist 'SHA256SUMS.txt'),[string[]]$sha,$utf8)
    Write-Output $sha
} finally {
    Pop-Location
    foreach ($key in $save.Keys) { [Environment]::SetEnvironmentVariable($key,$save[$key],'Process') }
}
