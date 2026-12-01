@echo off
rem Saves a Quest report zip to your Desktop to help sort out Quest problems.
rem It holds the headset model, the Echo VR version and which data files are there - no personal data.
setlocal
set "Q=/sdcard/Android/media/com.readyatdawn.r15/files"
call "%~dp0_common.bat" :findadb || goto :end
call "%~dp0_common.bat" :device || goto :end
echo Reading %MODEL%...
for /f "delims=" %%t in ('powershell -NoProfile -Command "Get-Date -Format yyyyMMdd-HHmmss"') do set "TS=%%t"
set "NAME=EchoChristmasLobby-quest-report-%TS%"
set "OUT=%TEMP%\%NAME%"
mkdir "%OUT%" >nul 2>&1
(
  echo $ getprop ro.product.model
  "%ADB%" shell getprop ro.product.model
  echo $ getprop ro.build.version.release
  "%ADB%" shell getprop ro.build.version.release
  echo $ Echo VR version
  "%ADB%" shell "dumpsys package com.readyatdawn.r15 | grep -m2 -E 'versionName|versionCode'"
  echo $ data files
  "%ADB%" shell "ls -la %Q%/_data/*/rad15/android/manifests %Q%/_data/*/rad15/android/packages 2>/dev/null"
  echo $ manifest checksums
  "%ADB%" shell "sha256sum %Q%/_data/*/rad15/android/manifests/* 2>/dev/null"
  echo $ last data checks
  "%ADB%" shell "grep -E 'data_check|data_packages|data_step' %Q%/nevr-sentinel.log 2>/dev/null | tail -n 6"
) > "%OUT%\info.txt" 2>&1
if exist "%LOCALAPPDATA%\EchoChristmasLobby\state.json" copy /y "%LOCALAPPDATA%\EchoChristmasLobby\state.json" "%OUT%\app-state.json" >nul
for /f "delims=" %%z in ('powershell -NoProfile -Command "$d=[Environment]::GetFolderPath('Desktop'); $z=Join-Path $d '%NAME%.zip'; Compress-Archive -Path '%OUT%' -DestinationPath $z -Force; $z"') do set "ZIP=%%z"
rmdir /s /q "%OUT%" >nul 2>&1
if not defined ZIP (
  echo The report couldn't be zipped.
  goto :end
)
echo.
echo Saved %ZIP%
:end
echo.
pause
