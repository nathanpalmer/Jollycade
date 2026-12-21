param([string]$GoExe = 'go', [string]$OutDir = (Join-Path $PSScriptRoot '..\Jollycade-Local-Trial'))
$ErrorActionPreference = 'Stop'
Push-Location $PSScriptRoot
try {
 $env:CGO_ENABLED = '0'
 $env:GOOS = 'windows'
 $env:GOARCH = 'amd64'
 $env:GOTOOLCHAIN = 'local'
 $env:GOSUMDB = 'sum.golang.org'
 $env:GOPROXY = 'https://proxy.golang.org'
 New-Item -ItemType Directory -Path $OutDir -Force | Out-Null
 $OutDir = (Resolve-Path -LiteralPath $OutDir).Path
 if ($OutDir.StartsWith($PSScriptRoot + [IO.Path]::DirectorySeparatorChar)) { throw 'Output must be outside the source tree' }
 & $GoExe mod verify
 if ($LASTEXITCODE) { throw 'Dependency verification failed' }
 & $GoExe run github.com/akavel/rsrc@v0.10.2 -ico icon.ico -arch amd64 -o rsrc_windows_amd64.syso
 if ($LASTEXITCODE) { throw 'Resource generation failed' }
 $inputFiles = Get-ChildItem -LiteralPath $PSScriptRoot -File -Recurse | Where-Object {
  $_.FullName -notmatch '[\\/]release[\\/]' -and $_.Extension -in '.go','.mod','.sum','.js','.css','.html','.woff','.ico','.syso','.ps1','.md','.txt','.json'
 } | Sort-Object FullName
 $sourceLines = foreach ($file in $inputFiles) {
  $rel = [IO.Path]::GetRelativePath($PSScriptRoot, $file.FullName).Replace('\','/')
  (Get-FileHash -LiteralPath $file.FullName -Algorithm SHA256).Hash.ToLowerInvariant() + '  ' + $rel
 }
 $sourceManifest = Join-Path $OutDir 'SOURCE-SHA256.txt'
 [IO.File]::WriteAllText($sourceManifest, ($sourceLines -join "`n") + "`n", [Text.UTF8Encoding]::new($false))
 $sourceHash = (Get-FileHash -LiteralPath $sourceManifest -Algorithm SHA256).Hash.ToLowerInvariant()
 $exePath = Join-Path $OutDir 'Jollycade.exe'
 $flags = '-H windowsgui -s -w -X main.buildSourceSHA=' + $sourceHash
 & $GoExe build -trimpath -buildvcs=false -ldflags $flags -o $exePath .
 if ($LASTEXITCODE) { throw 'Build failed' }
 $verifyPath = Join-Path $OutDir 'Jollycade.rebuild.exe'
 & $GoExe build -trimpath -buildvcs=false -ldflags $flags -o $verifyPath .
 if ($LASTEXITCODE) { throw 'Verification build failed' }
 $exeHash = (Get-FileHash -LiteralPath $exePath -Algorithm SHA256).Hash
 if ($exeHash -ne (Get-FileHash -LiteralPath $verifyPath -Algorithm SHA256).Hash) { throw 'The repeated build differs' }
 Remove-Item -LiteralPath $verifyPath
 Copy-Item -LiteralPath '.\LOCAL-BUILD.md' -Destination (Join-Path $OutDir 'START-HERE.md') -Force
 Copy-Item -LiteralPath '.\LICENSE.txt' -Destination $OutDir -Force
 @{
  version='1.6.0-local.9'; upstream='SamMcRoberts/Jollycade'; upstreamCommit='e17f9d9e0bc840b3ca1e38ed915f806ce1a8a4645341037f2d544a752f35f8b0';
  compiler=(& $GoExe version); sourceManifestSHA256=$sourceHash; executableSHA256=$exeHash.ToLowerInvariant();
  resourceGenerator='github.com/akavel/rsrc@v0.10.2'; repeatedBuildIdentical=$true; codeSigned=$false
 } | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $OutDir 'BUILD-INFO.json') -Encoding utf8
 & $GoExe version -m $exePath | Set-Content -LiteralPath (Join-Path $OutDir 'GO-BUILD-INFO.txt')
 Write-Output ('Built ' + $exePath)
 Write-Output ('SHA-256 ' + $exeHash)
} finally { Pop-Location }
