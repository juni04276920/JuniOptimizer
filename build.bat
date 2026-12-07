@echo off
setlocal EnableExtensions
cd /d "%~dp0"
title Juni Optimizer build

where go >nul 2>nul
if errorlevel 1 goto nogo

echo Go version:
go version
echo.

set CGO_ENABLED=0
set GOOS=windows
set GOARCH=amd64

set OUT=dist
if exist "..\server\" set OUT=..
if not exist "%OUT%\server\" mkdir "%OUT%\server"

echo [1/3] Building client ...
go build -trimpath -ldflags "-H=windowsgui -s -w" -o "%OUT%\Juni optimizer.exe" . > build.log 2>&1
if errorlevel 1 goto fail

echo [2/3] Building server ...
go build -trimpath -ldflags "-s -w" -o "%OUT%\server\JuniKeyServer.exe" ./cmd/keyserver >> build.log 2>&1
if errorlevel 1 goto fail

echo [3/3] Building linux server binary ...
set GOOS=linux
go build -trimpath -ldflags "-s -w" -o "%OUT%\server\JuniKeyServer-linux-amd64" ./cmd/keyserver >> build.log 2>&1

echo.
echo BUILD OK
echo   client : %OUT%\Juni optimizer.exe
echo   server : %OUT%\server\JuniKeyServer.exe
pause
exit /b 0

:nogo
echo.
echo [ERROR] Go is not installed or not in PATH.
echo   1. Install Go 1.23 or newer from https://go.dev/dl/   (or run: winget install GoLang.Go)
echo   2. Close this window, open a NEW one, and run build.bat again.
pause
exit /b 1

:fail
echo.
echo [ERROR] BUILD FAILED. Details:
echo ------------------------------------------------------------
type build.log
echo ------------------------------------------------------------
echo   - If it says "Access is denied": close Juni optimizer.exe / JuniKeyServer.exe and try again.
echo   - If it says "requires go >= ": install a newer Go (1.23+).
echo   - Send build.log to the developer if you need help.
pause
exit /b 1
