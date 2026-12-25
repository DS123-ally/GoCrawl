"""Build and package a standalone GoCrawl binary using the Go toolchain."""

import argparse
from datetime import datetime, timezone
import hashlib
import os
from pathlib import Path
import re
import shutil
import subprocess
import tarfile
import tempfile
import zipfile


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--os", choices=("windows", "linux", "darwin"), required=True)
    parser.add_argument("--arch", choices=("amd64", "arm64"), required=True)
    parser.add_argument("--output-dir", type=Path, default=Path("output/packages"))
    parser.add_argument("--version", default="dev", help="release label embedded in the executable")
    args = parser.parse_args()
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._+-]{0,127}", args.version):
        parser.error("version must use 1 to 128 letters, digits, dots, underscores, plus signs or hyphens")

    root = Path(__file__).resolve().parents[1]
    output = args.output_dir.resolve()
    output.mkdir(parents=True, exist_ok=True)
    name = f"gocrawl-{args.os}-{args.arch}"
    binary = "gocrawl.exe" if args.os == "windows" else "gocrawl"
    suffix = ".zip" if args.os == "windows" else ".tar.gz"
    archive = output / (name + suffix)
    env = dict(os.environ, GOOS=args.os, GOARCH=args.arch, CGO_ENABLED="0")
    commit = "unknown"
    try:
        revision = subprocess.run(["git", "rev-parse", "--verify", "HEAD"], cwd=root, capture_output=True, text=True)
        if revision.returncode == 0:
            commit = revision.stdout.strip()
            status = subprocess.run(["git", "status", "--porcelain"], cwd=root, capture_output=True, text=True)
            if status.returncode == 0 and status.stdout.strip():
                commit += "-dirty"
    except FileNotFoundError:
        pass
    built = datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    linker_flags = f"-s -w -X main.version={args.version} -X main.commit={commit} -X main.buildDate={built}"

    with tempfile.TemporaryDirectory(prefix=".gocrawl-package-", dir=output) as directory:
        stage = Path(directory)
        subprocess.run(
            ["go", "build", "-trimpath", "-ldflags", linker_flags, "-o", str(stage / binary), "./cmd/crawler"],
            cwd=root,
            env=env,
            check=True,
        )
        shutil.copyfile(root / "README.md", stage / "README.md")
        # Finish the archive before replacing any previously built package.
        temporary_archive = stage / archive.name
        if args.os == "windows":
            with zipfile.ZipFile(temporary_archive, "w", zipfile.ZIP_DEFLATED) as package:
                package.write(stage / binary, binary)
                package.write(stage / "README.md", "README.md")
        else:
            with tarfile.open(temporary_archive, "w:gz") as package:
                for filename, mode in ((binary, 0o755), ("README.md", 0o644)):
                    info = package.gettarinfo(str(stage / filename), arcname=filename)
                    info.mode = mode
                    with (stage / filename).open("rb") as source:
                        package.addfile(info, source)
        os.replace(temporary_archive, archive)

    checksum = hashlib.sha256(archive.read_bytes()).hexdigest()
    archive.with_name(archive.name + ".sha256").write_text(
        f"{checksum}  {archive.name}\n", encoding="utf-8"
    )
    print(archive)


if __name__ == "__main__":
    main()
