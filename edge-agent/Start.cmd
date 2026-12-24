@echo off
setlocal EnableExtensions DisableDelayedExpansion
set "rc=1"
set "mode="
if /i "%~1"=="--check" set "mode=--check"
pushd "%~dp0" || goto folder_error
echo Workshop folder: "%CD%"
if not exist "workshop.py" goto incomplete
if not exist "prepare.py" goto incomplete
if not exist "..\server\products.json" goto incomplete
set "venv=.venv\Scripts\python.exe"
if not exist "%venv%" goto repair
"%venv%" -I -c "import sys, importlib.util as u; sys.exit(sys.prefix == sys.base_prefix or any(u.find_spec(m) is None for m in ('trimesh','numpy','shapely','fontTools','manifold3d','mapbox_earcut','scipy','cryptography')))" >nul 2>&1
if errorlevel 1 goto repair
goto start

:repair
echo Missing or unusable Python environment: "%CD%\%venv%"
if not exist "Install.cmd" goto installer_missing
set "new_config="
if not exist "node.json" set "new_config=1"
echo Running the offline installer. Existing node.json will be kept.
call ".\Install.cmd" --no-pause
if errorlevel 1 goto install_failed
if not exist "%venv%" goto install_failed
if defined new_config goto setup

:start
if not exist "node.json" goto config_missing
"%venv%" -E -s -X utf8 workshop.py %mode%
set "rc=%errorlevel%"
goto done

:installer_missing
echo Missing "%CD%\Install.cmd". Copy Install.cmd from the latest Windows package into this folder.
goto done

:install_failed
echo Cannot start. Check the installation error above and run Install.cmd in this same folder.
goto done

:incomplete
echo Extract the complete package first. Keep edge-agent and server together.
goto done

:config_missing
echo Missing "%CD%\node.json". Copy node.example.json to node.json and configure it before starting.
goto done

:setup
echo First installation complete. Configure "%CD%\node.json" and run Start.cmd again.
goto done

:done
popd
goto exit

:folder_error
echo Cannot open the workshop folder "%~dp0". Extract the full ZIP into a writable folder.

:exit
if not defined mode if not "%rc%"=="0" pause
exit /b %rc%
