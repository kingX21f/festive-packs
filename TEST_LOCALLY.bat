@echo off
rem Build the screens WITHOUT publishing, then open a test installer that installs them on this PC only.
setlocal
cd /d "%~dp0"
call tools\findpy.bat || goto :end
%PY% tools\publish.py --local %* || goto :end
if exist EchoChristmasLobby-TEST.exe start "" EchoChristmasLobby-TEST.exe --source default
:end
echo.
pause
