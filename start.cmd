@echo off
rem Starts DataGate and the ngrok tunnel, both hidden.
rem Settings page: http://127.0.0.1:8091  (local only). Logs are in the logs folder.
setlocal
cd /d "%~dp0"
rem Your ngrok domain (like some-words.ngrok-free.dev) goes in ngrok-domain.txt
rem next to this file, one line. That file is private and is not in git.
set "DOMAIN="
if exist "%~dp0ngrok-domain.txt" set /p DOMAIN=<"%~dp0ngrok-domain.txt"
if not defined DOMAIN (
  echo No ngrok domain. Put yours, like some-words.ngrok-free.dev, in ngrok-domain.txt next to start.cmd.
  pause
  exit /b 1
)
for /f "tokens=* delims= " %%d in ("%DOMAIN%") do set "DOMAIN=%%d"
set "DOMAIN=%DOMAIN:https://=%"
if not exist logs mkdir logs

rem Stop anything left from an earlier run
taskkill /im DataGate.exe /t /f >nul 2>&1
taskkill /im mcp-filesystem-server.exe /t /f >nul 2>&1
taskkill /im github-mcp-server.exe /f >nul 2>&1
taskkill /im ngrok.exe /f >nul 2>&1
timeout /t 1 /nobreak >nul

rem Use this PC's Tailscale address for the links on the settings page (falls back to ngrok)
set "TSHOST="
for /f "usebackq delims=" %%h in (`powershell -NoProfile -Command "try { (tailscale status --json | ConvertFrom-Json).Self.DNSName.TrimEnd('.') } catch {}"`) do set "TSHOST=%%h"
if defined TSHOST (set "PUBLIC=https://%TSHOST%") else (set "PUBLIC=https://%DOMAIN%")
echo Public address: %PUBLIC%

echo Starting MCP server (hidden)...
powershell -NoProfile -Command "Start-Process -FilePath '%~dp0DataGate.exe' -ArgumentList 'serve','-public-url','%PUBLIC%' -WorkingDirectory '%~dp0' -WindowStyle Hidden -RedirectStandardOutput '%~dp0logs\server.out.log' -RedirectStandardError '%~dp0logs\server.log'"

timeout /t 2 /nobreak >nul
echo Starting ngrok (hidden)...
powershell -NoProfile -Command "Start-Process -FilePath 'ngrok' -ArgumentList 'http','8090','--url','https://%DOMAIN%','--inspect=false','--log','%~dp0logs\ngrok.log' -WindowStyle Hidden"

echo Starting Tailscale Funnel on port 8090 (background)...
tailscale funnel --bg 8090 >nul 2>&1
if errorlevel 1 echo Tailscale Funnel did not start. Is Tailscale running and signed in?

echo.
echo Running in the background. Settings page: http://127.0.0.1:8091
echo Run stop.cmd to stop everything.

rem Open the settings page in the default browser
start "" "http://127.0.0.1:8091"
timeout /t 4 >nul
