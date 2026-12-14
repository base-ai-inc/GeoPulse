@echo off
rem GeoView: starts the api-checker, the local agent and the server, each in its
rem own window, then opens the browser once the server answers. A service that is
rem already running is left alone, so after stopping only the server (Ctrl+C in its
rem window) running this again restarts just the server.
rem Double-click this file, or run start.cmd from cmd or PowerShell.
setlocal
cd /d "%~dp0"
set "CURL=%SystemRoot%\System32\curl.exe"
set "PS=powershell -NoExit -NoProfile -ExecutionPolicy Bypass -File "%~dp0scripts\dev.ps1""

where go >nul 2>nul || (echo Go is not installed or not on PATH. See todo.md. & pause & exit /b 1)
if not exist .env (echo No .env file yet. Run: powershell -ExecutionPolicy Bypass -File scripts\dev.ps1 init & pause & exit /b 1)

"%CURL%" -s -o nul --max-time 2 http://127.0.0.1:8090/health && (echo api-checker already running.) || start "GeoView api-checker" %PS% checker
"%CURL%" -s -o nul --max-time 2 http://127.0.0.1:8081/ && (echo agent already running.) || start "GeoView agent" %PS% agent
rem The page must say GeoView: another app answering on the port doesn't count.
"%CURL%" -s --max-time 2 http://localhost:8088/login | findstr /c:"GeoView" >nul && (echo server already running.) || start "GeoView server" %PS% run

echo Waiting for the server on http://localhost:8088 (the first start compiles, so it can take a minute)...
for /l %%i in (1,1,120) do (
    "%CURL%" -s --max-time 1 http://localhost:8088/login | findstr /c:"GeoView" >nul && goto ready
    "%SystemRoot%\System32\ping.exe" -n 2 127.0.0.1 >nul
)
echo The server did not answer within 2 minutes. Check the "GeoView server" window for errors.
pause
exit /b 1

:ready
start "" http://localhost:8088/
exit /b 0
