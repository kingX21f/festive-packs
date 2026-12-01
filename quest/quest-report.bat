@echo off
rem Saves a Quest report zip to your Desktop: what the add-on maker needs to build Quest screens.
rem It holds the headset model, the EchoVRCE version and the screen files' format - no personal data.
setlocal
set "Q=/sdcard/Android/media/com.readyatdawn.r15"
set "P=%Q%/asset_patches"
call "%~dp0_common.bat" :findadb || goto :end
call "%~dp0_common.bat" :device || goto :end
echo Reading %MODEL%...
for /f "delims=" %%t in ('powershell -NoProfile -Command "Get-Date -Format yyyyMMdd-HHmmss"') do set "TS=%%t"
set "NAME=EchoChristmasLobby-quest-report-%TS%"
set "OUT=%TEMP%\%NAME%"
mkdir "%OUT%\posters" >nul 2>&1
(
  echo $ getprop ro.product.model
  "%ADB%" shell getprop ro.product.model
  echo $ getprop ro.build.version.release
  "%ADB%" shell getprop ro.build.version.release
  echo $ EchoVRCE version
  "%ADB%" shell "dumpsys package com.readyatdawn.r15 | grep -m2 -E 'versionName|versionCode'"
  echo $ ls -la %P%
  "%ADB%" shell ls -la %P%
  echo $ ls -la %P%/posters
  "%ADB%" shell ls -la %P%/posters
  echo $ game manifests
  "%ADB%" shell "ls -la %Q%/files/_data/*/rad15/android/manifests 2>/dev/null"
) > "%OUT%\info.txt" 2>&1
"%ADB%" pull %P%/manifest.json "%OUT%\manifest.json" >nul 2>&1
for /f "delims=" %%f in ('""%ADB%" shell ls %P%/posters"') do (
  "%ADB%" exec-out "head -c 4096 %P%/posters/%%f" > "%OUT%\posters\%%f.head"
  "%ADB%" shell "stat -c %%s %P%/posters/%%f; sha256sum %P%/posters/%%f" > "%OUT%\posters\%%f.info"
)
for /f "delims=" %%z in ('powershell -NoProfile -Command "$d=[Environment]::GetFolderPath('Desktop'); $z=Join-Path $d '%NAME%.zip'; Compress-Archive -Path '%OUT%' -DestinationPath $z -Force; $z"') do set "ZIP=%%z"
rmdir /s /q "%OUT%" >nul 2>&1
if not defined ZIP (
  echo The report couldn't be zipped.
  goto :end
)
echo.
echo Saved %ZIP%
echo Send that file to the add-on maker.
:end
echo.
pause
