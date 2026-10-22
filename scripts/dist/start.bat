@echo off
cd /d "%~dp0"
set DATA_DIR=%~dp0data
set COOKIE_SECURE=false
"%~dp0notes-server-windows-amd64.exe"
pause
