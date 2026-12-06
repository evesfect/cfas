"""Build the assets for a CFAS GitHub release without publishing them."""

import argparse
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
BINARIES = ("cfas", "workreg", "validator")


def bundle(target, suffix, output):
    env = dict(os.environ, GOOS=target, GOARCH="amd64", GOAMD64="v1", CGO_ENABLED="0", GOWORK="off")
    with tempfile.TemporaryDirectory() as temp:
        stage = Path(temp)
        names = ["LICENSE"]
        shutil.copyfile(ROOT / "LICENSE", stage / "LICENSE")
        for binary in BINARIES:
            name = binary + suffix
            subprocess.run(
                ["go", "build", "-ldflags=-s -w", "-o", stage / name, f"./cmd/{binary}"],
                cwd=ROOT / binary, env=env, check=True,
            )
            (stage / name).chmod(0o755)
            names.append(name)
        if target == "windows":
            with zipfile.ZipFile(output, "w", zipfile.ZIP_DEFLATED) as archive:
                for name in names:
                    archive.write(stage / name, name)
        else:
            with tarfile.open(output, "w:gz") as archive:
                for name in names:
                    entry = archive.gettarinfo(stage / name, name)
                    entry.mode = 0o755 if name in BINARIES else 0o644
                    with (stage / name).open("rb") as src:
                        archive.addfile(entry, src)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path, help="new directory for the release assets")
    args = parser.parse_args()
    if args.output.exists():
        parser.error(f"output already exists: {args.output}")
    args.output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=args.output.parent) as temp:
        assets = Path(temp) / "assets"
        assets.mkdir()
        checksums = []
        for target, suffix, extension in (("windows", ".exe", "zip"), ("linux", "", "tar.gz")):
            name = f"cfas-{target}-amd64.{extension}"
            output = assets / name
            bundle(target, suffix, output)
            with output.open("rb") as archive:
                checksums.append(f"{hashlib.file_digest(archive, 'sha256').hexdigest()}  {name}\n")
        (assets / "SHA256SUMS").write_text("".join(checksums), encoding="ascii", newline="\n")
        for name in ("install.ps1", "install.sh"):
            (assets / name).write_text(
                (ROOT / "scripts" / name).read_text(encoding="utf-8"), encoding="utf-8", newline="\n"
            )
        assets.rename(args.output.resolve())
    print(f"Release assets: {args.output}")


if __name__ == "__main__":
    main()
