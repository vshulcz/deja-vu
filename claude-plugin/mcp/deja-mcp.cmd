@echo off
rem Windows half of mcp/deja-mcp. The manifest names the launcher without an
rem extension. macOS and Linux run the POSIX script by its shebang. On Windows,
rem Claude Code starts the command through cmd.exe, which resolves the same path
rem to this file by PATHEXT. Do not name the manifest's command deja-mcp.sh:
rem Claude Code runs a .sh command as `sh <path>`, and that fails wherever
rem Git's sh is not on PATH.
rem
rem The search order is the POSIX script's: DEJA_BIN, then PATH, then the places
rem installers put deja.
setlocal

if defined DEJA_BIN if exist "%DEJA_BIN%" set "DEJA=%DEJA_BIN%" & goto run

rem $PATH: keeps where.exe out of the current directory, which is the project
rem the client opened, so a deja.cmd checked into a repository does not run. An
rem extensionless hit is npm's POSIX shim beside deja.cmd, which cmd cannot run.
for /f "delims=" %%p in ('where $PATH:deja 2^>nul') do if not "%%~xp"=="" set "DEJA=%%p" & goto run

for %%p in (
	"%USERPROFILE%\.local\bin\deja.exe"
	"%USERPROFILE%\go\bin\deja.exe"
	"%USERPROFILE%\.cargo\bin\deja.exe"
	"%LOCALAPPDATA%\Programs\deja\deja.exe"
	"%LOCALAPPDATA%\Microsoft\WinGet\Links\deja.exe"
) do if exist %%p set "DEJA=%%~p" & goto run
rem An unset SCOOP would expand to nothing and probe \shims on the current drive.
if defined SCOOP if exist "%SCOOP%\shims\deja.exe" set "DEJA=%SCOOP%\shims\deja.exe" & goto run
if exist "%USERPROFILE%\scoop\shims\deja.exe" set "DEJA=%USERPROFILE%\scoop\shims\deja.exe" & goto run

rem No binary: fail loudly rather than register a server that answers nothing.
>&2 echo deja binary not found - install it with: winget install vshulcz.deja-vu, or: scoop install deja-vu
exit /b 1

:run
"%DEJA%" mcp
