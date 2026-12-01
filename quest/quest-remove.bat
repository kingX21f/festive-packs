@echo off
rem Takes the Christmas screens off the Quest and gives EchoVRCE its own lobby screens back.
setlocal
set "P=/sdcard/Android/media/com.readyatdawn.r15/asset_patches"
set "TMPM=%TEMP%\ecl-quest-manifest.json"
call "%~dp0_common.bat" :findadb || goto :end
call "%~dp0_common.bat" :device || goto :end
"%ADB%" shell "ls -d %P%/posters_xmas >/dev/null 2>&1 && echo yes" | find "yes" >nul || (echo %MODEL% doesn't have the Christmas screens - nothing to remove.& goto :end)
choice /c YN /m "Take the Christmas screens off %MODEL%"
if errorlevel 2 goto :end
"%ADB%" pull %P%/manifest.json "%TMPM%" >nul 2>&1 || (echo Couldn't read the Quest's patch list.& goto :end)
copy /y "%TMPM%" "%TEMP%\ecl-quest-manifest.backup.json" >nul
powershell -NoProfile -Command "$p=$env:TEMP+'\ecl-quest-manifest.json'; $t=[IO.File]::ReadAllText($p); [IO.File]::WriteAllText($p, $t.Replace('posters_xmas/','posters/'))" || (echo Couldn't edit the patch list.& goto :end)
"%ADB%" push "%TMPM%" %P%/manifest.json >nul 2>&1 || (echo Couldn't write the patch list back - nothing was changed.& goto :end)
"%ADB%" shell rm -rf %P%/posters_xmas
echo.
echo Done. Restart Echo VR on the headset.
echo (A copy of the old patch list is in %TEMP%\ecl-quest-manifest.backup.json.)
echo If EchoChristmasLobby.exe is installed on this PC, remove it there too (Settings, Remove),
echo or it will put the screens back the next time the Quest is plugged in.
:end
echo.
pause
