@echo off
setlocal
rem LocalBridge AirDrop runtime uninstall wrapper (safe for spaces and Unicode paths).
fltmc >nul 2>&1
if %errorlevel% neq 0 (
  set "LB_CMD_SELF=%~f0"
  set "LB_CMD_ARGS=%*"
  if "%~1"=="" (
    powershell -NoProfile -Command "Start-Process -FilePath $env:LB_CMD_SELF -Verb RunAs"
  ) else (
    powershell -NoProfile -Command "Start-Process -FilePath $env:LB_CMD_SELF -ArgumentList $env:LB_CMD_ARGS -Verb RunAs"
  )
  exit /b
)
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0uninstall-airdrop.ps1" %*
echo.
pause
