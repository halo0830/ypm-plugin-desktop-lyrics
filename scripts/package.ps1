$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$go = 'D:\Go\bin\go.exe'
if (-not (Test-Path $go)) { throw 'Go not found at D:\Go\bin\go.exe' }
$env:GOFLAGS = '-mod=mod'
$env:CGO_ENABLED = '0'
$env:GOOS = 'windows'
$env:GOARCH = 'amd64'
# Ship build: this app only uses MyGo's native UI, so leave out the inspector,
# the ffi downloader and WebView2 support. production=1 marks it as a release.
& $go build -trimpath -buildvcs=false -tags 'mygo_noinspector,mygo_nodownload,mygo_nowebview' -ldflags '-s -w -buildid= -X github.com/egoist/mygo.production=1' -o (Join-Path $root 'bin\windows-x64\ypm-desktop-lyrics.exe') ./cmd/ypm-desktop-lyrics
Remove-Item Env:GOARCH, Env:GOOS
$version = (Get-Content (Join-Path $root 'plugin.json') -Raw -Encoding UTF8 | ConvertFrom-Json).version
$dist = Join-Path $root 'dist'
New-Item -ItemType Directory -Force -Path $dist | Out-Null
$stage = Join-Path $dist 'stage'
if (Test-Path $stage) { Remove-Item $stage -Recurse -Force }
New-Item -ItemType Directory -Force -Path $stage | Out-Null
foreach ($name in @('plugin.json', 'index.js', 'icon.png', 'README.md', 'CHANGELOG.md', 'LICENSE')) {
  Copy-Item (Join-Path $root $name) (Join-Path $stage $name)
}
Copy-Item (Join-Path $root 'locales') (Join-Path $stage 'locales') -Recurse
New-Item -ItemType Directory -Force -Path (Join-Path $stage 'bin') | Out-Null
foreach ($arch in @('windows-x64')) {
  New-Item -ItemType Directory -Force -Path (Join-Path $stage "bin\$arch") | Out-Null
  Copy-Item (Join-Path $root "bin\$arch\ypm-desktop-lyrics.exe") (Join-Path $stage "bin\$arch\ypm-desktop-lyrics.exe")
}
$zip = Join-Path $dist ('ypm-plugin-desktop-lyrics-' + $version + '.zip')
if (Test-Path $zip) { Remove-Item $zip -Force }
Compress-Archive -Path (Join-Path $stage '*') -DestinationPath $zip -CompressionLevel Optimal
Remove-Item $stage -Recurse -Force
"Built $zip"
Get-Item $zip | Select-Object Length, FullName | Format-List
