#!/usr/bin/env python3
"""Check the standalone gateway models with a pinned TLC release."""

import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory
from urllib.request import urlopen


FORMAL = Path(__file__).resolve().parent.parent / "formal"
MODELS = ("Admission", "StartRate")
TLC_URL = "https://github.com/tlaplus/tlaplus/releases/download/v1.8.0/tla2tools.jar"
TLC_SHA256 = "b6cd3c359d6b9f5ee8af6699fb8e0e87606cbbff644954fbe79fd8f4b68da6f7"
MODEL_TIMEOUT = 120


def prepare_jar(jar):
    local_jar = os.environ.get("TLA2TOOLS_JAR")
    if local_jar:
        shutil.copyfile(Path(local_jar).expanduser(), jar)
    else:
        print(f"Downloading TLC from {TLC_URL}", flush=True)
        with urlopen(TLC_URL, timeout=30) as response, jar.open("wb") as target:
            shutil.copyfileobj(response, target)

    digest = hashlib.sha256()
    with jar.open("rb") as source:
        for chunk in iter(lambda: source.read(1 << 20), b""):
            digest.update(chunk)
    actual = digest.hexdigest()
    if actual != TLC_SHA256:
        raise ValueError(f"tla2tools.jar SHA-256 mismatch: expected {TLC_SHA256}, got {actual}")


def check_model(java, jar, model):
    print(f"Checking {model} with TLC", flush=True)
    workdir = jar.parent / model
    workdir.mkdir()
    for extension in ("tla", "cfg"):
        name = f"{model}.{extension}"
        shutil.copyfile(FORMAL / name, workdir / name)
    try:
        result = subprocess.run(
            [java, "-Xmx512m", "-XX:+UseParallelGC", f"-Djava.io.tmpdir={workdir}",
             "-cp", str(jar), "tlc2.TLC", "-workers", "1", "-config", f"{model}.cfg", model],
            cwd=workdir, timeout=MODEL_TIMEOUT,
        )
    except subprocess.TimeoutExpired:
        print(f"TLC timed out checking {model} after {MODEL_TIMEOUT} seconds", file=sys.stderr)
        return False
    if result.returncode != 0:
        print(f"TLC failed checking {model} (exit code {result.returncode})", file=sys.stderr)
        return False
    return True


def main():
    java = shutil.which("java")
    if not java:
        print("Java is required to run TLC", file=sys.stderr)
        return 1
    java = str(Path(java).absolute())

    try:
        with TemporaryDirectory(prefix="bps-tla-") as directory:
            jar = Path(directory).resolve() / "tla2tools.jar"
            prepare_jar(jar)
            results = [check_model(java, jar, model) for model in MODELS]
            return 0 if all(results) else 1
    except (OSError, ValueError) as error:
        print(f"TLA+ check failed: {error}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
