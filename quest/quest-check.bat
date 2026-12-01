@echo off
rem Is the Quest connected and allowed, and is Echo VR's data there? (only reads, changes nothing)
rem Everything it finds is also saved to quest\quest-check.txt
setlocal
set "OUTF=%~dp0quest-check.txt"
call "%~dp0_common.bat" :findadb || goto :end
call "%~dp0_common.bat" :device || goto :end
echo Headset: %MODEL% - connected and allowed
echo Looking for EchoVRCE on the headset, this takes a few seconds...
(
  echo == headset
  echo %MODEL%
  "%ADB%" shell getprop ro.build.version.release
  echo == Echo VR packages
  "%ADB%" shell "pm list packages | grep -i -E 'readyatdawn|echo|r15|nevr'"
  "%ADB%" shell "dumpsys package com.readyatdawn.r15 | grep -m3 -E 'versionName|versionCode|dataDir'"
  echo == app folders on shared storage
  "%ADB%" shell "ls -la /sdcard/Android/media/ /sdcard/Android/data/ /sdcard/Android/obb/ 2>&1 | grep -i -E 'readyatdawn|echo|r15|nevr|^/'"
  "%ADB%" shell "ls -la /sdcard/ 2>&1"
  echo == Echo VR folders
  "%ADB%" shell "for d in /sdcard/Android/media/com.readyatdawn.r15 /sdcard/Android/media/com.readyatdawn.r15/files /sdcard/Android/data/com.readyatdawn.r15 /sdcard/Android/data/com.readyatdawn.r15/files /sdcard/readyatdawn /sdcard/Android/obb/com.readyatdawn.r15; do echo \"-- $d\"; ls -la $d 2>&1; done"
  echo == everything in Echo VR's folder
  "%ADB%" shell "find /sdcard/Android/media/com.readyatdawn.r15/ -maxdepth 5 2>/dev/null | grep -v -E '/_data/.*/(packages|manifests)/' | head -300"
  echo == folders named asset_patches or posters anywhere
  "%ADB%" shell "find /sdcard/ -maxdepth 8 -type d \( -iname asset_patches -o -iname posters \) 2>/dev/null"
  echo == what EchoVRCE's log says about patches and posters
  "%ADB%" shell "grep -i -E 'patch|poster|asset|nevr.*version|runtime' /sdcard/Android/media/com.readyatdawn.r15/files/nevr-sentinel.log | head -120"
) > "%OUTF%" 2>&1
"%ADB%" pull /sdcard/Android/media/com.readyatdawn.r15/files/nevr-sentinel.log "%~dp0nevr-sentinel.log" >nul 2>&1
"%ADB%" shell "ls /sdcard/Android/media/com.readyatdawn.r15/files/_data/*/rad15/android/manifests/48037dc70b0ecab2 >/dev/null 2>&1 && echo yes" | find "yes" >nul && (echo Echo VR data on the headset: found) || (echo Echo VR data: not found - start Echo VR on the headset once, then check again)
echo.
echo Saved what was found to:
echo   %OUTF%
:end
echo.
pause
