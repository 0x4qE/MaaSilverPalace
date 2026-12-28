"""Build native/sp_native C++20 shared library with MSVC 2022 priority on Windows."""

from __future__ import annotations

import argparse
import os
import platform
import shutil
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
NATIVE_DIR = ROOT / "native" / "sp_native"
DEFAULT_OUT_DIR = ROOT / "native" / "build"

SOURCES = (
    "src/silver_cue.cpp",
    "src/spatial_locator.cpp",
    "src/wasapi_loopback_win.cpp",
    "src/c_api.cpp",
)

VSWHERE_CANDIDATES = (
    Path(os.environ.get("PROGRAMFILES(X86)", r"C:\Program Files (x86)"))
    / "Microsoft Visual Studio"
    / "Installer"
    / "vswhere.exe",
    Path(os.environ.get("PROGRAMFILES", r"C:\Program Files"))
    / "Microsoft Visual Studio"
    / "Installer"
    / "vswhere.exe",
)


def shared_lib_name(sys_name: str | None = None) -> str:
    target = (sys_name or platform.system()).lower()
    if target.startswith("win"):
        return "sp_native.dll"
    if target == "darwin":
        return "libsp_native.dylib"
    return "libsp_native.so"


def detect_msvc_2022() -> str | None:
    """Return Visual Studio 2022 installation path via vswhere.exe when available."""
    for vswhere in VSWHERE_CANDIDATES:
        if not vswhere.is_file():
            continue
        proc = subprocess.run(
            [
                str(vswhere),
                "-version",
                "[17.0,18.0)",
                "-requires",
                "Microsoft.VisualStudio.Component.VC.Tools.x86.x64",
                "-latest",
                "-property",
                "installationPath",
            ],
            capture_output=True,
            text=True,
            check=False,
        )
        if proc.returncode == 0:
            found = proc.stdout.strip()
            if found:
                return found
    return None


def cmake_configure_args(src_dir: Path, build_dir: Path, config: str = "Release") -> list[str]:
    """Select MSVC 2022 x64 generator first on Windows so WASAPI headers always resolve."""
    args = ["cmake", "-S", str(src_dir), "-B", str(build_dir)]
    if platform.system().lower().startswith("win"):
        if detect_msvc_2022() is not None:
            args.extend(["-G", "Visual Studio 17 2022", "-A", "x64"])
        elif shutil.which("cl") and shutil.which("ninja"):
            args.extend(["-G", "Ninja", f"-DCMAKE_BUILD_TYPE={config}"])
        else:
            args.extend(["-G", "Visual Studio 17 2022", "-A", "x64"])
    else:
        args.append(f"-DCMAKE_BUILD_TYPE={config}")
    return args


def build_sp_native(out_dir: Path = DEFAULT_OUT_DIR) -> Path:
    out_dir.mkdir(parents=True, exist_ok=True)
    lib_name = shared_lib_name()
    lib_path = out_dir / lib_name
    src_paths = [str(NATIVE_DIR / rel) for rel in SOURCES]
    inc_pub = str(NATIVE_DIR / "include")
    inc_priv = str(NATIVE_DIR / "src")

    sys_name = platform.system().lower()
    built_ok = False

    if sys_name.startswith("win"):
        cmake = shutil.which("cmake")
        if cmake:
            build_tmp = out_dir / "cmake_msvc"
            cfg_cmd = cmake_configure_args(NATIVE_DIR, build_tmp, "Release")
            if subprocess.run(cfg_cmd, check=False).returncode == 0:
                subprocess.run(
                    [cmake, "--build", str(build_tmp), "--config", "Release"],
                    check=True,
                )
                for candidate in (
                    build_tmp / "Release" / lib_name,
                    build_tmp / lib_name,
                ):
                    if candidate.is_file():
                        shutil.copy2(candidate, lib_path)
                        built_ok = True
                        break
        if not built_ok:
            cl = shutil.which("cl")
            if cl:
                cmd = [
                    cl,
                    "/nologo",
                    "/std:c++20",
                    "/O2",
                    "/EHsc",
                    "/W4",
                    "/WX",
                    "/LD",
                    "/DSP_NATIVE_BUILD=1",
                    f"/I{inc_pub}",
                    f"/I{inc_priv}",
                    *src_paths,
                    "ole32.lib",
                    "mmdevapi.lib",
                    f"/Fe:{lib_path}",
                ]
                subprocess.run(cmd, cwd=out_dir, check=True)
                built_ok = True
        if not built_ok:
            msg = "Failed to build sp_native.dll on Windows (install MSVC 2022 C++ x64 build tools)."
            raise RuntimeError(msg)
    else:
        compiler = shutil.which("g++") or shutil.which("clang++") or shutil.which("c++")
        if not compiler:
            msg = "No C++20 compiler (g++ / clang++) found to build sp_native."
            raise RuntimeError(msg)

        shared_flags = ["-dynamiclib"] if sys_name == "darwin" else ["-shared"]
        cmd = [
            compiler,
            "-std=c++20",
            "-O3",
            "-fPIC",
            *shared_flags,
            "-Wall",
            "-Wextra",
            "-Werror",
            "-pthread",
            "-DSP_NATIVE_BUILD=1",
            "-I",
            inc_pub,
            "-I",
            inc_priv,
            *src_paths,
            "-o",
            str(lib_path),
        ]
        subprocess.run(cmd, cwd=ROOT, check=True)

    install_agent = ROOT / "install" / "agent"
    if install_agent.is_dir():
        dst = install_agent / lib_name
        if dst.resolve() != lib_path.resolve():
            shutil.copy2(lib_path, dst)

    return lib_path


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Build native/sp_native shared library.")
    parser.add_argument(
        "--out-dir",
        type=Path,
        default=DEFAULT_OUT_DIR,
        help="Output directory for compiled sp_native shared library (default: native/build).",
    )
    args = parser.parse_args(argv)
    built = build_sp_native(args.out_dir.resolve())
    print(f"Built sp_native -> {built}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
