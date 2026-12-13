# 署名なしの .msi を作る。Windows の PowerShell で実行する。CI と同じ WiX を使う。
#   dotnet tool install --global wix --version 4.0.6
#   wix extension add --global WixToolset.UI.wixext/4.0.6
# 使い方: ./make-msi.ps1 -Version 1.0.0 -Binary ..\..\dist\bin\windows-amd64\dcx.exe -Arch x64 -OutDir ..\..\dist\release
param(
  [Parameter(Mandatory = $true)][string]$Version,
  [Parameter(Mandatory = $true)][string]$Binary,
  [ValidateSet('x64', 'arm64')][string]$Arch = 'x64',
  [string]$OutDir = '..\..\dist\release'
)
$ErrorActionPreference = 'Stop'
Set-Location $PSScriptRoot

# MSI の版は 数字.数字.数字 だけ。1.0.0-rc1 のような接尾辞は落とす
$msiVersion = ($Version -split '-')[0]
if ($msiVersion -notmatch '^\d+\.\d+\.\d+$') { throw "版は x.y.z の形で指定してください: $Version" }

New-Item -ItemType Directory -Force -Path $OutDir | Out-Null
$license = Join-Path $env:TEMP 'dcx-license.rtf'
$text = (Get-Content -Raw -Encoding UTF8 ..\..\LICENSE) -replace '\\', '\\' -replace '\{', '\{' -replace '\}', '\}'
# RTF の Unicode エスケープで、日本語の著作権者名を ASCII の RTF ファイルに保存する。
$text = [regex]::Replace($text, '[^\x00-\x7F]', {
  param($match)
  $codeUnit = [int][char]$match.Value
  if ($codeUnit -ge 32768) { $codeUnit -= 65536 }
  return "\u$codeUnit`?"
})
$text = ($text -split "`r?`n") -join '\par '
Set-Content -Encoding ASCII -Path $license -Value ('{\rtf1\ansi\uc1\deff0 {\fonttbl{\f0 Courier New;}}\f0\fs18 ' + $text + '}')

$out = Join-Path $OutDir "dcx_${Version}_windows_${Arch}.msi"
wix build dcx.wxs -arch $Arch -ext WixToolset.UI.wixext -loc dcx.ja-JP.wxl -culture ja-JP `
  -d Version=$msiVersion -d Binary=$Binary -d LicenseRtf=$license -o $out
if ($LASTEXITCODE -ne 0) { throw "WiX のビルドに失敗しました: $LASTEXITCODE" }
Write-Host $out
