# harkmcp CLI installer for Windows (PowerShell, no admin needed).
#   irm https://github.com/BolinoIR/harkmcp/releases/latest/download/install.ps1 | iex
$ErrorActionPreference = 'Stop'
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'x64' }
$dir  = Join-Path $env:LOCALAPPDATA 'harkmcp'
$zip  = Join-Path $env:TEMP "harkmcp-cli-windows-$arch.zip"
Write-Host "Downloading harkmcp ($arch)..."
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
Invoke-WebRequest "https://github.com/BolinoIR/harkmcp/releases/latest/download/harkmcp-cli-windows-$arch.zip" -OutFile $zip -UseBasicParsing
New-Item -ItemType Directory -Force -Path $dir | Out-Null
Expand-Archive -Path $zip -DestinationPath $dir -Force
Remove-Item $zip
$path = [Environment]::GetEnvironmentVariable('Path', 'User')
if (($path -split ';') -notcontains $dir) {
  [Environment]::SetEnvironmentVariable('Path', ($path.TrimEnd(';') + ";$dir"), 'User')
  $env:Path += ";$dir"
}
Write-Host ""
Write-Host "harkmcp is installed in $dir" -ForegroundColor Green
& (Join-Path $dir 'harkmcp.exe') version
Write-Host ""
Write-Host "Next (in a new terminal):"
Write-Host "  harkmcp ngrok YOUR_NGROK_TOKEN [your-domain.ngrok-free.dev]   # optional: use ngrok instead of Cloudflare"
Write-Host "  harkmcp chat       # starts the server if needed, then the Hark chat in your terminal"
Write-Host "  harkmcp connect    # the URL and token to give Hark"
