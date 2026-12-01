@echo off
rem Is the Quest connected, allowed, and does it have EchoVRCE? (only reads, changes nothing)
setlocal
set "Q=/sdcard/Android/media/com.readyatdawn.r15/asset_patches"
call "%~dp0_common.bat" :findadb || goto :end
echo Using %ADB%
echo.
call "%~dp0_common.bat" :device || goto :end
echo Headset:          %MODEL% - connected and allowed
"%ADB%" shell pm list packages com.readyatdawn.r15 | find "com.readyatdawn.r15" >nul && (echo EchoVRCE:         installed) || (echo EchoVRCE:         NOT installed on this headset& goto :end)
"%ADB%" shell "ls %Q%/manifest.json >/dev/null 2>&1 && echo yes" | find "yes" >nul && (echo EchoVRCE patches: found) || (echo EchoVRCE patches: missing - start Echo VR on the headset once& goto :end)
"%ADB%" shell "ls -d %Q%/posters_xmas >/dev/null 2>&1 && echo yes" | find "yes" >nul && (echo Christmas screens: ON) || (echo Christmas screens: off)
echo.
echo EchoVRCE's lobby posters on the headset:
"%ADB%" shell ls -la %Q%/posters
:end
echo.
pause
