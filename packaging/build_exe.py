"""Build the single-file harkmcp executable for this OS:  python packaging/build_exe.py"""
import platform
import subprocess
import sys

arch = "arm64" if platform.machine().lower() in ("arm64", "aarch64") else "x64"
plat = {"Windows": "win32", "Darwin": "darwin"}.get(platform.system(), "linux")
name = f"harkmcp-{plat}-{arch}"

subprocess.check_call([
    sys.executable, "-m", "PyInstaller", "--onefile", "--clean", "--noconfirm",
    "--name", name,
    "--collect-submodules", "uvicorn",
    "--collect-submodules", "mcp",
    "--collect-data", "mcp",
    "--hidden-import", "harkmcp.server",
    "--hidden-import", "harkmcp.bridge",
    "--hidden-import", "harkmcp.tunnel",
    "packaging/entry.py",
])
print(f"dist/{name}{'.exe' if plat == 'win32' else ''}")
