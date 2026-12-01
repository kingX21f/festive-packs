@echo off
rem Sets PY to a Python 3 that has numpy + pillow (installs them the first time).
set "PY="
where py >nul 2>nul && set "PY=py -3"
if not defined PY (where python >nul 2>nul && set "PY=python")
if not defined PY (
  echo Python 3 isn't installed. Get it from https://www.python.org/downloads/ ^(tick "Add python.exe to PATH"^), then run this again.
  exit /b 1
)
%PY% -c "import numpy, PIL" >nul 2>nul && exit /b 0
echo Installing the two Python packages the builder needs ^(numpy, pillow^)...
%PY% -m pip install --user --quiet numpy pillow || exit /b 1
exit /b 0
