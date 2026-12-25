@echo off
setlocal
title ImanJo security update
where git >nul 2>nul || (echo Git is not installed on this PC. & goto fail)

call :private back || goto fail
call :private Astroimanjo || goto fail
call :upload back eaf1b2c5924c3bdb1b96f1fe3cfaed0bd8fe5f09 || goto fail
call :upload Astroimanjo ebcfc55462538708deea1d243be4f9ef5f94332f || goto fail

echo.
echo ==========================================
echo   DONE. Both projects are on GitHub now.
echo ==========================================
pause
exit /b 0

:private
set "code="
for /f %%c in ('curl.exe -s -m 30 -o NUL -w "%%{http_code}" https://github.com/alemancenter/%1') do set "code=%%c"
if "%code%"=="404" exit /b 0
if "%code%"=="200" (
  echo.
  echo STOP: "%1" is still PUBLIC. Nothing was uploaded.
  echo The settings page opens now. At the bottom: Change visibility - Private.
  echo Then run this file again.
  start "" "https://github.com/alemancenter/%1/settings"
  exit /b 1
)
echo Could not check GitHub for "%1" ^(code %code%^). Check your internet connection.
exit /b 1

:upload
echo.
echo === %1 ===
cd /d "%USERPROFILE%\Documents\%1" || exit /b 1
git checkout main || exit /b 1
git merge --ff-only %2 || exit /b 1
git push origin main || exit /b 1
exit /b 0

:fail
echo.
echo ==========================================
echo   NOT FINISHED. Send Claude a screenshot.
echo ==========================================
pause
exit /b 1
