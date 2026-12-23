@echo off
setlocal EnableExtensions DisableDelayedExpansion
pushd "%~dp0" || exit /b 1
set "rc=1"
if not exist "wheels\*.whl" goto incomplete
if not exist "requirements.txt" goto incomplete
if not exist "node.example.json" goto incomplete
if not exist "..\server\products.json" goto incomplete

set "check=import sys,struct; sys.exit(0 if sys.version_info[:2]==(3,12) and struct.calcsize('P')==8 else 1)"
set "python_cmd=py -3.12"
%python_cmd% -I -c "%check%" >nul 2>&1
if not errorlevel 1 goto install
set "python_cmd=python"
%python_cmd% -I -c "%check%" >nul 2>&1
if not errorlevel 1 goto install
echo Install Python 3.12 x64 with the Python Launcher or add it to PATH.
goto done

:install
%python_cmd% -I -m venv .venv || goto failed
set "venv=.venv\Scripts\python.exe"
"%venv%" -I -m pip --isolated install --no-index --find-links wheels --only-binary=:all: -r requirements.txt || goto failed
"%venv%" -I -m pip check || goto failed
if exist "node.json" goto configured
copy /b "node.example.json" "node.json" >nul || goto failed
:configured
echo Installation complete. Edit node.json, then run Start.cmd.
set "rc=0"
goto done

:incomplete
echo Extract the full Windows package including the server and wheels folders first.
goto done

:failed
echo Installation failed. Check the error above.

:done
popd
if /i not "%~1"=="--no-pause" pause
exit /b %rc%
