@echo off
rem Rebuilds dist\EchoChristmasLobby.exe (needs Go: https://go.dev/dl/).
rem Bump appVersion in main.go first so installed copies update themselves.
setlocal
cd /d "%~dp0"
set GOOS=windows
set GOARCH=amd64
set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w -H windowsgui" -o ..\dist\EchoChristmasLobby.exe . || (pause & exit /b 1)
for /f tokens^=2^ delims^=^" %%v in ('findstr /c:"var appVersion" main.go') do (echo %%v> ..\dist\installer-version.txt)
echo Built dist\EchoChristmasLobby.exe
type ..\dist\installer-version.txt
pause
