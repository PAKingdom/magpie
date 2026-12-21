param([string]$Tag='pfbridge-v0.1.0-beta.1')
$ErrorActionPreference='Stop'
Set-StrictMode -Version Latest
Set-Location (Resolve-Path "$PSScriptRoot/../..")
function Invoke-GoBuildStep {
    & go @args
    if ($LASTEXITCODE -ne 0) { throw "Go step failed ($LASTEXITCODE)" }
}
if ($Tag -notmatch '^pfbridge-v\d+\.\d+\.\d+-beta\.\d+$') {throw 'Expected PFBridge beta tag'}
if (!(Select-String -SimpleMatch ('const version = "'+$Tag.Substring(10)+'"') -Path cmd/pfbridge/main.go -Quiet)) {throw 'Version mismatch'}
$dest='dist/pfbridge'
New-Item -ItemType Directory -Force $dest | Out-Null
if (Get-ChildItem $dest -Force) { throw 'Use an empty dist/pfbridge' }
$env:GOOS='linux'
$env:GOARCH='amd64'
$env:CGO_ENABLED='0'
Invoke-GoBuildStep build -trimpath -buildvcs=false -ldflags '-s -w' -o cmd/pfbridge/client.bin ./cmd/pfbridge
$env:GOOS='windows'
Invoke-GoBuildStep test -count=1 -tags pfsetup ./cmd/pfbridge
Invoke-GoBuildStep vet -tags pfsetup ./cmd/pfbridge
$exe="$dest/Magpie-PFBridge-Setup-x64.exe"
Invoke-GoBuildStep build -trimpath -buildvcs=false -tags pfsetup -ldflags '-s -w' -o $exe ./cmd/pfbridge
Copy-Item LICENSE $dest
$portable=New-Item -ItemType Directory "$dest/portable"
Copy-Item LICENSE $portable
Copy-Item $exe "$portable/pfbridge.exe"
foreach($name in 'README.md','README.zh-CN.md','RELEASE.md') {
  Copy-Item "cmd/pfbridge/$name" $dest
  Copy-Item "cmd/pfbridge/$name" $portable
}
Compress-Archive -Path "$portable/*" -DestinationPath "$dest/Magpie-PFBridge-Portable-x64.zip"
Remove-Item -LiteralPath $portable -Recurse
$lines=Get-ChildItem $dest -File | Sort-Object Name | ForEach-Object { (Get-FileHash $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant()+'  '+$_.Name }
$checksumPath = Join-Path (Resolve-Path $dest).Path 'SHA256SUMS'
[System.IO.File]::WriteAllText($checksumPath, ($lines -join "`n") + "`n", [System.Text.Encoding]::ASCII)
