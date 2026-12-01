@echo off
rem Publish a new version of the add-on: builds the screens from addon\content.json + addon\art,
rem then makes a GitHub release. Everyone who installed it gets the update within the hour.
setlocal
cd /d "%~dp0"
call tools\findpy.bat || goto :end
%PY% tools\publish.py --gh %*
:end
echo.
pause
