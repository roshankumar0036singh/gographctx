#!/usr/bin/env python3
"""Build npm main + platform optionalDependencies packages from GoReleaser binaries."""

from __future__ import annotations

import argparse
import io
import json
import os
import stat
import tarfile
import urllib.request
import zipfile
from pathlib import Path

PACKAGE_NAME = "gographctx"
REPO = "roshankumar0036singh/gographctx"
MCP_NAME = "io.github.roshankumar0036singh/gographctx"

# (goos, goarch, archive_ext, binary_name, node_os, node_cpu)
TARGETS = [
    ("linux", "amd64", "tar.gz", "gographctx", "linux", "x64"),
    ("linux", "arm64", "tar.gz", "gographctx", "linux", "arm64"),
    ("darwin", "amd64", "tar.gz", "gographctx", "darwin", "x64"),
    ("darwin", "arm64", "tar.gz", "gographctx", "darwin", "arm64"),
    ("windows", "amd64", "zip", "gographctx.exe", "win32", "x64"),
    ("windows", "arm64", "zip", "gographctx.exe", "win32", "arm64"),
]


def extract_binary(archive_bytes: bytes, ext: str, binary_name: str) -> bytes:
    if ext == "tar.gz":
        with tarfile.open(fileobj=io.BytesIO(archive_bytes), mode="r:gz") as tf:
            for member in tf.getmembers():
                if member.isfile() and os.path.basename(member.name) == binary_name:
                    f = tf.extractfile(member)
                    if f is not None:
                        return f.read()
    elif ext == "zip":
        with zipfile.ZipFile(io.BytesIO(archive_bytes)) as zf:
            for name in zf.namelist():
                if os.path.basename(name) == binary_name:
                    return zf.read(name)
    raise FileNotFoundError(f"Binary {binary_name!r} not found in archive")


def pkg_name(base: str, scope: str) -> str:
    return f"{scope}/{base}" if scope else base


def write_json(path: Path, data: dict) -> None:
    path.write_text(json.dumps(data, indent=2) + "\n", encoding="utf-8")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--version", required=True, help="Package version (e.g. 0.1.0 or v0.1.0)")
    parser.add_argument("--out-dir", default="dist/npm", help="Output directory for generated npm packages")
    parser.add_argument("--scope", default="", help="Optional npm scope (e.g. @roshankumar0036singh)")
    parser.add_argument("--registry", default="", help="Optional publishConfig.registry URL")
    parser.add_argument("--archives-dir", default="", help="Local directory with GoReleaser archives")
    args = parser.parse_args()

    version = args.version.lstrip("v")
    tag = f"v{version}"
    scope = args.scope.strip().rstrip("/")
    if scope and not scope.startswith("@"):
        scope = f"@{scope}"

    out_dir = Path(args.out_dir)
    out_dir.mkdir(parents=True, exist_ok=True)

    repo_root = Path(__file__).resolve().parent.parent
    readme_text = (repo_root / "README.md").read_text(encoding="utf-8")
    license_text = (repo_root / "LICENSE").read_text(encoding="utf-8")

    optional_deps: dict[str, str] = {}
    platform_map_entries: list[str] = []

    for goos, goarch, ext, binary_name, node_os, node_cpu in TARGETS:
        archive_name = f"{PACKAGE_NAME}_{version}_{goos}_{goarch}.{ext}"
        if args.archives_dir:
            archive_path = Path(args.archives_dir) / archive_name
            print(f"Reading {archive_path}...")
            archive_bytes = archive_path.read_bytes()
        else:
            url = f"https://github.com/{REPO}/releases/download/{tag}/{archive_name}"
            print(f"Downloading {url}...")
            with urllib.request.urlopen(url) as resp:
                archive_bytes = resp.read()

        binary_bytes = extract_binary(archive_bytes, ext, binary_name)
        plat_suffix = f"{node_os}-{node_cpu}"
        full_plat_name = pkg_name(f"{PACKAGE_NAME}-{plat_suffix}", scope)
        optional_deps[full_plat_name] = version
        platform_map_entries.append(f'  "{plat_suffix}": ["{full_plat_name}", "bin/{binary_name}"]')

        plat_dir = out_dir / f"{PACKAGE_NAME}-{plat_suffix}"
        bin_dir = plat_dir / "bin"
        bin_dir.mkdir(parents=True, exist_ok=True)

        bin_path = bin_dir / binary_name
        bin_path.write_bytes(binary_bytes)
        os.chmod(bin_path, stat.S_IRWXU | stat.S_IRGRP | stat.S_IXGRP | stat.S_IROTH | stat.S_IXOTH)

        plat_pkg: dict = {
            "name": full_plat_name,
            "version": version,
            "description": f"Platform binary for {PACKAGE_NAME} ({plat_suffix}).",
            "license": "MIT",
            "repository": {
                "type": "git",
                "url": f"git+https://github.com/{REPO}.git",
            },
            "os": [node_os],
            "cpu": [node_cpu],
            "preferUnplugged": True,
        }
        if args.registry:
            plat_pkg["publishConfig"] = {"registry": args.registry}

        write_json(plat_dir / "package.json", plat_pkg)
        (plat_dir / "LICENSE").write_text(license_text, encoding="utf-8")
        (plat_dir / "README.md").write_text(
            f"# {full_plat_name}\n\nPlatform-specific binary package for `{pkg_name(PACKAGE_NAME, scope)}`.\n",
            encoding="utf-8",
        )
        print(f"Prepared {full_plat_name} in {plat_dir}")

    main_name = pkg_name(PACKAGE_NAME, scope)
    main_dir = out_dir / "main"
    main_bin_dir = main_dir / "bin"
    main_bin_dir.mkdir(parents=True, exist_ok=True)

    launcher_js = (
        "#!/usr/bin/env node\n"
        '"use strict";\n\n'
        "const { spawnSync } = require(\"node:child_process\");\n\n"
        "const PLATFORMS = {\n"
        + ",\n".join(platform_map_entries)
        + "\n};\n\n"
        "const key = `${process.platform}-${process.arch}`;\n"
        "const target = PLATFORMS[key];\n"
        "if (!target) {\n"
        "  console.error(`Unsupported platform for gographctx: ${key}`);\n"
        "  process.exit(1);\n"
        "}\n\n"
        "const [pkgName, binRelPath] = target;\n"
        "let binPath;\n"
        "try {\n"
        "  binPath = require.resolve(`${pkgName}/${binRelPath}`);\n"
        "} catch (err) {\n"
        "  console.error(`Failed to locate binary package ${pkgName}. Try reinstalling without --no-optional.`);\n"
        "  process.exit(1);\n"
        "}\n\n"
        "const res = spawnSync(binPath, process.argv.slice(2), { stdio: \"inherit\" });\n"
        "if (res.error) {\n"
        "  console.error(res.error.message);\n"
        "  process.exit(1);\n"
        "}\n"
        "process.exit(res.status === null ? 1 : res.status);\n"
    )
    launcher_path = main_bin_dir / "gographctx.js"
    launcher_path.write_text(launcher_js, encoding="utf-8")
    os.chmod(launcher_path, stat.S_IRWXU | stat.S_IRGRP | stat.S_IXGRP | stat.S_IROTH | stat.S_IXOTH)

    main_pkg: dict = {
        "name": main_name,
        "version": version,
        "description": "AST call graph & blast radius intelligence MCP server for Python, TypeScript, and Go.",
        "mcpName": MCP_NAME,
        "license": "MIT",
        "repository": {
            "type": "git",
            "url": f"git+https://github.com/{REPO}.git",
        },
        "homepage": f"https://github.com/{REPO}",
        "bugs": {
            "url": f"https://github.com/{REPO}/issues",
        },
        "keywords": [
            "mcp",
            "model-context-protocol",
            "ast",
            "call-graph",
            "code-graph",
            "blast-radius",
            "gographctx",
        ],
        "bin": {
            "gographctx": "bin/gographctx.js",
        },
        "optionalDependencies": optional_deps,
    }
    if args.registry:
        main_pkg["publishConfig"] = {"registry": args.registry}

    write_json(main_dir / "package.json", main_pkg)
    (main_dir / "LICENSE").write_text(license_text, encoding="utf-8")
    (main_dir / "README.md").write_text(readme_text, encoding="utf-8")
    print(f"Prepared {main_name} in {main_dir}")


if __name__ == "__main__":
    main()
