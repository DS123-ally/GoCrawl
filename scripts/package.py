"""Build and package a standalone GoCrawl binary using the Go toolchain."""

import argparse
import hashlib
import os
from pathlib import Path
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
    args = parser.parse_args()

    root = Path(__file__).resolve().parents[1]
    output = args.output_dir.resolve()
    output.mkdir(parents=True, exist_ok=True)
    name = f"gocrawl-{args.os}-{args.arch}"
    binary = "gocrawl.exe" if args.os == "windows" else "gocrawl"
    suffix = ".zip" if args.os == "windows" else ".tar.gz"
    archive = output / (name + suffix)
    env = dict(os.environ, GOOS=args.os, GOARCH=args.arch, CGO_ENABLED="0")

    with tempfile.TemporaryDirectory(prefix=".gocrawl-package-", dir=output) as directory:
        stage = Path(directory)
        subprocess.run(
            ["go", "build", "-trimpath", "-ldflags", "-s -w", "-o", str(stage / binary), "./cmd/crawler"],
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
