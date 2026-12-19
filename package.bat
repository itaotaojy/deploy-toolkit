@echo off
rem Local package for deploy-toolkit-go: go build + dist archive
rem For one-click commit + push + tag + GitHub Release, pass -Publish (see package.ps1)
rem Usage: double-click this file; CLI options see package.ps1 (e.g. -SkipBuild -NoOpen -Publish)
setlocal
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0package.ps1" %*
set EC=%ERRORLEVEL%
rem pause only when launched by double-click (cmd /c), not from an open terminal
echo %cmdcmdline% | findstr /i /c:"/c" >nul
if not errorlevel 1 pause
exit /b %EC%