@echo off
rem Shared bits for the Quest scripts:  call _common.bat :findadb   /   call _common.bat :device
goto %1

:findadb
set "ADB="
for /f "delims=" %%p in ('where adb 2^>nul') do if not defined ADB set "ADB=%%p"
if not defined ADB if exist "%APPDATA%\SideQuest\platform-tools\adb.exe" set "ADB=%APPDATA%\SideQuest\platform-tools\adb.exe"
if not defined ADB if exist "%LOCALAPPDATA%\Android\Sdk\platform-tools\adb.exe" set "ADB=%LOCALAPPDATA%\Android\Sdk\platform-tools\adb.exe"
if not defined ADB if exist "%LOCALAPPDATA%\EchoChristmasLobby\platform-tools\adb.exe" set "ADB=%LOCALAPPDATA%\EchoChristmasLobby\platform-tools\adb.exe"
if defined ADB exit /b 0
echo adb wasn't found.
echo Get it one of these ways:
echo  - open EchoChristmasLobby.exe, go to the Quest page and click "Get USB tools", or
echo  - download Android SDK Platform-Tools from https://developer.android.com/tools/releases/platform-tools
echo    and put adb.exe on your PATH.
exit /b 1

:device
set "STATE="
set "MODEL="
"%ADB%" start-server >nul 2>&1
for /f "skip=1 tokens=1,2" %%a in ('""%ADB%" devices"') do if not defined STATE if not "%%b"=="" set "STATE=%%b"
if not defined STATE (
  echo No headset found. Plug it in with a USB-C data cable and check that developer mode is on.
  exit /b 1
)
if /i "%STATE%"=="unauthorized" (
  echo The headset is plugged in but hasn't allowed this PC yet.
  echo Put it on and select Allow on "Allow USB debugging?" - tick "Always allow from this computer".
  exit /b 1
)
if /i not "%STATE%"=="device" (
  echo The headset isn't ready - its state is "%STATE%". Unplug it and plug it back in.
  exit /b 1
)
for /f "delims=" %%m in ('""%ADB%" shell getprop ro.product.model"') do set "MODEL=%%m"
exit /b 0
