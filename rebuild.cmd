@echo off
rem Stops everything, rebuilds DataGate.exe from the source,
rem gets github-mcp-server.exe if it is missing, then starts everything again.
setlocal
cd /d "%~dp0"
call "%~dp0stop.cmd"
echo Building...
go build -o DataGate.exe . || (echo Build failed. & pause & exit /b 1)
if not exist github-mcp-server.exe (
  echo Getting github-mcp-server.exe...
  powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0get-github-server.ps1" || (echo Download failed. & pause & exit /b 1)
)
call "%~dp0start.cmd"
