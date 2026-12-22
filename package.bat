@echo off
rem Deploy Toolkit one-click release script.
rem - Double-click this file: one-click publish to GitHub
rem   (auto version bump -> build -> dist zip -> commit -> push -> tag -> GitHub Release).
rem - package.bat local: build + dist zip only, never publish to GitHub.
rem   You can append package.ps1 options, e.g. package.bat local -SkipBuild -NoOpen
rem - package.bat token: change/save GitHub Release token (prompted without echo).
rem - package.bat help: show Chinese help.
rem - Other arguments are forwarded to package.ps1 without publishing:
rem     package.bat -DryRun -Publish -Bump auto   preview the release plan
rem     package.bat -SkipBuild                     local package only (same as local)
rem     package.bat -Publish -Bump none            republish/replace assets of current version
setlocal EnableExtensions
set "PS1=%~dp0package.ps1"

if /i "%~1"=="token" (
  powershell -NoProfile -ExecutionPolicy Bypass -File "%PS1%" -SetToken
  goto :finish
)

if /i "%~1"=="help" goto :help
if /i "%~1"=="-h" goto :help
if /i "%~1"=="--help" goto :help
if "%~1"=="/?" goto :help

if /i "%~1"=="local" (
  powershell -NoProfile -ExecutionPolicy Bypass -File "%PS1%" %2 %3 %4 %5 %6 %7 %8 %9
) else if "%~1"=="" (
  powershell -NoProfile -ExecutionPolicy Bypass -File "%PS1%" -Publish -Bump auto
) else (
  powershell -NoProfile -ExecutionPolicy Bypass -File "%PS1%" %*
)
goto :finish

:help
powershell -NoProfile -ExecutionPolicy Bypass -File "%PS1%" -Help

:finish
set "EC=%ERRORLEVEL%"

rem Pause only when launched by double-click (cmd /c), not from an open terminal.
echo %cmdcmdline% | findstr /i /c:"/c" >nul
if not errorlevel 1 pause
exit /b %EC%