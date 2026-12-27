#!/usr/bin/env python3
"""Create release archives with deterministic Unix metadata.

Git/MSYS tar on Windows often loses the executable bit for Linux
binaries. This helper writes the tar/zip entries explicitly instead of
trusting host filesystem modes or host-specific tar implementations.
"""

import argparse
import os
import tarfile
import zipfile
from pathlib import Path


def tar_filter(exec_name: str):
    def fix(info: tarfile.TarInfo) -> tarfile.TarInfo:
        info.uid = 0
        info.gid = 0
        info.uname = ""
        info.gname = ""
        base = info.name.rsplit("/", 1)[-1]
        if info.isdir() or base == exec_name:
            info.mode = 0o755
        elif info.isfile():
            info.mode = 0o644
        return info

    return fix


def tar_archive(src: Path, out: Path, exec_name: str) -> None:
    with tarfile.open(out, "w:gz") as tf:
        tf.add(src, arcname=src.name, recursive=False,
               filter=tar_filter(exec_name))
        for root, dirs, files in os.walk(src):
            dirs.sort()
            files.sort()
            rootp = Path(root)
            for d in dirs:
                p = rootp / d
                tf.add(p, arcname=p.relative_to(src.parent),
                       recursive=False, filter=tar_filter(exec_name))
            for f in files:
                p = rootp / f
                tf.add(p, arcname=p.relative_to(src.parent),
                       recursive=False, filter=tar_filter(exec_name))


def zipinfo_for(rel: Path, is_dir: bool, executable: bool) -> zipfile.ZipInfo:
    zi = zipfile.ZipInfo(rel.as_posix() + ("/" if is_dir else ""))
    mode = 0o40755 if is_dir else (0o100755 if executable else 0o100644)
    zi.external_attr = mode << 16
    zi.compress_type = zipfile.ZIP_DEFLATED
    zi.create_system = 3  # Unix metadata, even when built on Windows.
    return zi


def zip_archive(src: Path, out: Path, exec_name: str) -> None:
    with zipfile.ZipFile(out, "w", zipfile.ZIP_DEFLATED) as zf:
        zf.writestr(zipinfo_for(Path(src.name), True, False), b"")
        for root, dirs, files in os.walk(src):
            dirs.sort()
            files.sort()
            rootp = Path(root)
            for d in dirs:
                p = rootp / d
                rel = p.relative_to(src.parent)
                zf.writestr(zipinfo_for(rel, True, False), b"")
            for f in files:
                p = rootp / f
                rel = p.relative_to(src.parent)
                executable = f == exec_name
                zf.writestr(zipinfo_for(rel, False, executable), p.read_bytes())


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("source_dir", type=Path)
    ap.add_argument("output", type=Path)
    ap.add_argument("format", choices=("tar.gz", "zip"))
    ap.add_argument("exec_name")
    args = ap.parse_args()

    src = args.source_dir.resolve()
    if not src.is_dir():
        raise SystemExit(f"source directory not found: {src}")
    if not (src / args.exec_name).is_file():
        raise SystemExit(f"executable missing: {src / args.exec_name}")
    args.output.parent.mkdir(parents=True, exist_ok=True)
    if args.format == "tar.gz":
        tar_archive(src, args.output, args.exec_name)
    else:
        zip_archive(src, args.output, args.exec_name)


if __name__ == "__main__":
    main()
