@echo off
rem Takes the Christmas screens off the Quest: puts Echo VR's original file list back and deletes the
rem add-on's extra data file. Uses the backup EchoChristmasLobby.exe saved on this PC when it installed.
setlocal
set "APP=%LOCALAPPDATA%\EchoChristmasLobby\EchoChristmasLobby.exe"
if not exist "%APP%" set "APP=%~dp0..\dist\EchoChristmasLobby.exe"
if not exist "%APP%" (
  echo EchoChristmasLobby.exe wasn't found on this PC.
  echo Open the app, go to the Quest page and click "Remove from Quest" instead.
  goto :end
)
call "%~dp0_common.bat" :findadb || goto :end
call "%~dp0_common.bat" :device || goto :end
choice /c YN /m "Take the Christmas screens off %MODEL%"
if errorlevel 2 goto :end
for %%d in ("%ADB%") do set "PATH=%%~dpd;%PATH%"
"%APP%" --do quest-remove --log "%TEMP%\ecl-quest-remove.txt"
type "%TEMP%\ecl-quest-remove.txt" | findstr /v /b "@progress"
del "%TEMP%\ecl-quest-remove.txt" >nul 2>&1
echo.
echo If anything still looks wrong, reinstalling Echo VR on the headset also puts its own screens back.
:end
echo.
pause
