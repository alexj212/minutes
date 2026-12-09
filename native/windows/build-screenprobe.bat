@echo off
setlocal enabledelayedexpansion

rem Builds the S0 screen-capture spike (docs/screen.md). Same toolchain probe
rem as build.bat: take an install that is complete, not the newest.
rem Usage from WSL:  cmd.exe /c native\windows\build-screenprobe.bat [sdkversion]

set "VCVARS="
for %%C in (
  "C:\Program Files\Microsoft Visual Studio\18\Enterprise\VC\Auxiliary\Build"
  "C:\Program Files\Microsoft Visual Studio\2022\Enterprise\VC\Auxiliary\Build"
  "C:\Program Files\Microsoft Visual Studio\2022\Professional\VC\Auxiliary\Build"
  "C:\Program Files\Microsoft Visual Studio\2022\Community\VC\Auxiliary\Build"
  "C:\Program Files (x86)\Microsoft Visual Studio\2019\Enterprise\VC\Auxiliary\Build"
  "C:\Program Files (x86)\Microsoft Visual Studio\2019\Professional\VC\Auxiliary\Build"
  "C:\Program Files (x86)\Microsoft Visual Studio\2019\Community\VC\Auxiliary\Build"
) do (
  if not defined VCVARS (
    if exist "%%~C\vcvarsall.bat" if exist "%%~C\vcvars64.bat" set "VCVARS=%%~C\vcvars64.bat"
  )
)
if not defined VCVARS (echo ERROR: no complete MSVC toolchain found. & exit /b 1)

call "!VCVARS!" %1 >nul
if errorlevel 1 (echo ERROR: vcvars failed & exit /b 1)
echo SDK !WindowsSDKVersion!

set "OUTDIR=%~dp0..\..\dist"
if not exist "%OUTDIR%" mkdir "%OUTDIR%"
cl.exe /nologo /EHsc /O2 /W3 /MT /std:c++17 /permissive- ^
  "%~dp0screenprobe.cpp" ^
  /Fe:"%OUTDIR%\minutes-screenprobe.exe" /Fo:"%OUTDIR%\\"
if errorlevel 1 (echo ERROR: compile failed & exit /b 1)
del "%OUTDIR%\screenprobe.obj" 2>nul
echo Built %OUTDIR%\minutes-screenprobe.exe
