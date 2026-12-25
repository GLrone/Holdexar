@echo off
setlocal
title Holdexar Go (dev)
cd /d "%~dp0"
set "HOLDEXAR_INSTALL_ROOT=%CD%"
if not defined HOLDEXAR_PORT set "HOLDEXAR_PORT=28767"
set "HOLDEXAR_LOCK_PORT=28966"
set "HOLDEXAR_DEV_WATCH=%HOLDEXAR_INSTALL_ROOT%\server-go"

if not defined HOLDEXAR_DEV_BIN set "HOLDEXAR_DEV_BIN=%LOCALAPPDATA%\Holdexar-dev-bin"
set "DEVBIN=%HOLDEXAR_DEV_BIN%"
if "%DEVBIN:~-1%"=="\" set "DEVBIN=%DEVBIN:~0,-1%"
if not exist "%DEVBIN%" mkdir "%DEVBIN%"
if errorlevel 1 exit /b 1
if not defined HOLDEXAR_DEV_BUILD_DIR set "HOLDEXAR_DEV_BUILD_DIR=%DEVBIN%\reload"

powershell -NoProfile -NonInteractive -Command "$s=Get-Item -LiteralPath (Join-Path $env:DEVBIN 'serverd.exe') -EA 0; $h=Get-Item -LiteralPath (Join-Path $env:DEVBIN 'Holdexar.exe') -EA 0; if(!$s -or !$h){exit 1}; $t=if($s.LastWriteTimeUtc -lt $h.LastWriteTimeUtc){$s.LastWriteTimeUtc}else{$h.LastWriteTimeUtc}; $root=$env:HOLDEXAR_INSTALL_ROOT; $extra=@('go.work','go.work.sum') | ForEach-Object { Join-Path $root $_ } | Where-Object { Test-Path -LiteralPath $_ }; if($extra | Get-Item -EA 0 | Where-Object { $_.LastWriteTimeUtc -gt $t }){exit 1}; $skip=@('.exe','.md','.gitignore','.mts'); $dirs=@('server-go','desktop\windowhost','shared\hostkit') | ForEach-Object { Join-Path $root $_ }; if(Get-ChildItem -LiteralPath $dirs -Recurse -File -EA 0 | Where-Object { $skip -notcontains $_.Extension -and !$_.Name.EndsWith('_test.go') -and $_.LastWriteTimeUtc -gt $t } | Select-Object -First 1){exit 1}; exit 0" >nul 2>&1
if "%ERRORLEVEL%"=="0" goto :run

call go build -o "%DEVBIN%" ./server-go/cmd/serverd ./desktop/windowhost
set "EXITCODE=%ERRORLEVEL%"
if not "%EXITCODE%"=="0" goto :done

move /y "%DEVBIN%\windowhost.exe" "%DEVBIN%\Holdexar.exe" >nul
set "EXITCODE=%ERRORLEVEL%"
if not "%EXITCODE%"=="0" goto :done

:run
set "HOLDEXAR_SERVER_EXE=%DEVBIN%\serverd.exe"
call "%DEVBIN%\Holdexar.exe" %*
set "EXITCODE=%ERRORLEVEL%"

:done
if %EXITCODE% neq 0 pause
exit /b %EXITCODE%
