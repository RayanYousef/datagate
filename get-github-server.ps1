# Downloads GitHub's official MCP server (github-mcp-server.exe) next to
# DataGate.exe. Run again any time to update it.
#   powershell -ExecutionPolicy Bypass -File .\get-github-server.ps1
$ErrorActionPreference = 'Stop'
$here = $PSScriptRoot
$rel = Invoke-RestMethod 'https://api.github.com/repos/github/github-mcp-server/releases/latest'
$asset = $rel.assets | Where-Object { $_.name -match 'Windows_x86_64\.zip$' } | Select-Object -First 1
if (-not $asset) { throw 'No Windows x86_64 download in the latest release.' }
$tmp = Join-Path $env:TEMP ('ghmcp-' + [guid]::NewGuid())
New-Item -ItemType Directory $tmp | Out-Null
$zip = Join-Path $tmp $asset.name
Invoke-WebRequest $asset.browser_download_url -OutFile $zip
Expand-Archive $zip -DestinationPath $tmp -Force
$exe = Get-ChildItem $tmp -Recurse -Filter 'github-mcp-server.exe' | Select-Object -First 1
if (-not $exe) { throw 'github-mcp-server.exe not found in the download.' }
Get-Process github-mcp-server -ErrorAction SilentlyContinue | Stop-Process -Force
Copy-Item $exe.FullName (Join-Path $here 'github-mcp-server.exe') -Force
Remove-Item $tmp -Recurse -Force
Write-Host "Installed github-mcp-server $($rel.tag_name)"
