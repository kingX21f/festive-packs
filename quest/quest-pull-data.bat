@echo off
rem Copies Echo VR's game data from the Quest to this PC (into _xmas_theme\quest-data).
rem Only copies - nothing on the headset changes. It's a few GB, so it takes a few minutes.
setlocal
call "%~dp0_common.bat" :findadb || goto :end
call "%~dp0_common.bat" :device || goto :end
set "DEST=%~dp0..\..\quest-data"
mkdir "%DEST%" >nul 2>&1
echo Copying Echo VR's data from %MODEL% to:
echo   %DEST%
echo This takes a few minutes. Keep the headset plugged in.
echo.
"%ADB%" pull /sdcard/Android/media/com.readyatdawn.r15/files/_data "%DEST%"
if errorlevel 1 (
  echo.
  echo The copy didn't finish. Check the cable and run this again.
  goto :end
)
echo.
echo Done.
:end
echo.
pause
