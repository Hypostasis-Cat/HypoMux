"""Build the two public Linux gateway archives from the current checkout."""

import argparse
import gzip
import hashlib
import io
import os
from pathlib import Path
import platform
import re
import subprocess
import tarfile
import tempfile


ROOT = Path(__file__).resolve().parents[2]
# Explicit inputs only. A developer's gateway-data or lab identities must never ship.
SUPPORT_FILES = (
    ("tools/gateway/install-user-service.sh", 0o755),
    ("tools/gateway/hypomux-gateway.service", 0o644),
    ("docs/architecture/multipath/deploy.md", 0o644),
    ("LICENSE", 0o644),
)


def archive(path, executable, timestamp):
    # Fix both gzip and tar metadata so retrying a release produces the same bytes.
    with path.open("wb") as output, gzip.GzipFile(
        filename="", mode="wb", fileobj=output, mtime=0, compresslevel=9
    ) as gz, tarfile.open(fileobj=gz, mode="w", format=tarfile.USTAR_FORMAT) as tar:
        directory = tarfile.TarInfo("hypomux-gateway")
        directory.type = tarfile.DIRTYPE
        directory.mode = 0o700
        directory.mtime = timestamp
        tar.addfile(directory)

        def add(name, mode, content):
            item = tarfile.TarInfo(f"{directory.name}/{name}")
            item.mode = mode
            item.mtime = timestamp
            item.size = len(content)
            tar.addfile(item, io.BytesIO(content))

        add("hypomux-server", 0o755, executable)
        for source, mode in SUPPORT_FILES:
            source = ROOT / source
            add(source.name, mode, source.read_bytes().replace(b"\r\n", b"\n"))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("version", help="validated release version without the v prefix")
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    if not re.fullmatch(r"\d+\.\d+\.\d+(?:-(?:beta|rc)\.[1-9]\d*)?", args.version, re.ASCII):
        parser.error("invalid release version")
    timestamp = int(subprocess.check_output(["git", "log", "-1", "--format=%ct"], cwd=ROOT))
    args.output.mkdir(parents=True, exist_ok=True)
    checksums = []
    with tempfile.TemporaryDirectory() as temp:
        binary = Path(temp).resolve() / "hypomux-server"
        for arch, machine in (("amd64", 62), ("arm64", 183)):
            subprocess.run(
                ["go", "-C", "engine", "build", "-mod=readonly", "-trimpath", "-buildvcs=false",
                 f"-ldflags=-s -w -X main.releaseVersion={args.version}",
                 "-o", str(binary), "./cmd/hypomux-server"],
                cwd=ROOT, check=True, env=dict(os.environ, CGO_ENABLED="0", GOOS="linux", GOARCH=arch),
            )
            exe = binary.read_bytes()
            if exe[:6] != b"\x7fELF\x02\x01" or int.from_bytes(exe[18:20], "little") != machine:
                raise RuntimeError(f"expected a Linux {arch} executable")
            if args.version.encode("ascii") not in exe:
                raise RuntimeError(f"missing release version in Linux {arch} executable")
            if platform.system() == "Linux" and platform.machine() == {"amd64": "x86_64", "arm64": "aarch64"}[arch]:
                if subprocess.check_output([binary, "version"], text=True).strip() != args.version:
                    raise RuntimeError("native gateway reports a different release version")
            path = args.output / f"HypoMux-Server-{args.version}-linux-{arch}.tar.gz"
            archive(path, exe, timestamp)
            checksums.append(f"{hashlib.sha256(path.read_bytes()).hexdigest()}  {path.name}\n")
    (args.output / "SHA256SUMS.txt").write_bytes("".join(checksums).encode("ascii"))


if __name__ == "__main__":
    main()
