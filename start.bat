@echo off
rem Run harkmcp from source on Windows without VS Code.
where python >nul 2>nul || (echo Install Python 3.10+ from python.org first & pause & exit /b 1)
if not exist .venv (python -m venv .venv && .venv\Scripts\pip install -q .)
.venv\Scripts\harkmcp.exe %*
pause
