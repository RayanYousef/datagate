@echo off
rem Stops the ngrok tunnel first (cuts outside access), then DataGate
rem and GitHub's server that it runs. The old name, mcp-filesystem-server.exe,
rem is stopped too, in case it is still running from before the rename.
taskkill /im ngrok.exe /f >nul 2>&1 && echo ngrok stopped. || echo ngrok was not running.
taskkill /im DataGate.exe /t /f >nul 2>&1 && echo DataGate stopped. || echo DataGate was not running.
taskkill /im mcp-filesystem-server.exe /t /f >nul 2>&1 && echo Old MCP server stopped.
taskkill /im github-mcp-server.exe /f >nul 2>&1
timeout /t 3 >nul
