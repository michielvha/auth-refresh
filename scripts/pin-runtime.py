"""Pin the plugin to a published release: verify its signed checksums, measure each binary, write the lock."""
import hashlib
import io
import json
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import tempfile

REPO = "michielvha/auth-refresh"
PLATFORMS = ("darwin_amd64", "darwin_arm64", "linux_amd64", "linux_arm64")
ROOT = Path(__file__).resolve().parent.parent
LIMIT = 128 * 1024 * 1024


def fetch(url, target):
    subprocess.run([
        "curl", "--fail", "--location", "--silent", "--show-error", "--retry", "3",
        "--max-time", "120", "--max-filesize", str(LIMIT), "--output", str(target), url,
    ], check=True, timeout=400)


def verified_checksums(base, work):
    sums, sig, keyring = work / "checksums.txt", work / "checksums.txt.sig", work / "release.gpg"
    fetch(base + "/checksums.txt", sums)
    fetch(base + "/checksums.txt.sig", sig)
    gpg = ["gpg", "--batch", "--homedir", str(work), "--no-default-keyring", "--keyring", str(keyring)]
    subprocess.run(gpg + ["--yes", "--dearmor", "--output", str(keyring),
                          str(ROOT / "release-signing-key.asc")], check=True, capture_output=True)
    result = subprocess.run(gpg + ["--verify", str(sig), str(sums)],
                            capture_output=True, text=True)
    if result.returncode:
        raise ValueError("checksums.txt signature does not verify against release-signing-key.asc")
    table = {}
    for line in sums.read_text().splitlines():
        digest, name = line.split()
        table[name] = digest
    return table


def measure(version, base, table, work):
    assets = {}
    for key in PLATFORMS:
        name = "auth-refresh_" + version + "_" + key + ".tar.gz"
        archive = work / name
        fetch(base + "/" + name, archive)
        data = archive.read_bytes()
        digest = hashlib.sha256(data).hexdigest()
        if table.get(name) != digest:
            raise ValueError(name + " does not match the signed checksums")
        with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as bundle:
            member = bundle.getmember("auth-refresh")
            if not member.isfile():
                raise ValueError(name + " holds no regular auth-refresh binary")
            binary = bundle.extractfile(member).read(LIMIT + 1)
        assets[key] = {
            "url": base + "/" + name,
            "asset_sha256": digest,
            "binary_sha256": hashlib.sha256(binary).hexdigest(),
        }
    return assets


def set_version(path, version):
    text = path.read_text()
    updated, count = re.subn(r'("version":\s*")[^"]*(")', r"\g<1>" + version + r"\g<2>", text, count=1)
    if count != 1:
        raise ValueError(str(path) + " has no version field")
    path.write_text(updated)


def main():
    if len(sys.argv) != 2 or not re.fullmatch(r"v?\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?", sys.argv[1]):
        raise ValueError("usage: pin-runtime.py <version>, for example v0.2.4")
    version = sys.argv[1].removeprefix("v")
    base = "https://github.com/" + REPO + "/releases/download/v" + version
    with tempfile.TemporaryDirectory(prefix="auth-refresh-pin-") as staged:
        work = Path(staged)
        assets = measure(version, base, verified_checksums(base, work), work)
    lock = {"version": version, "assets": assets}
    (ROOT / "auth-refresh.lock.json").write_text(json.dumps(lock, indent=2) + "\n")
    for manifest in ("plugin.json", ".claude-plugin/plugin.json"):
        set_version(ROOT / manifest, version)
    print("pinned " + version)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError, tarfile.TarError, subprocess.SubprocessError) as error:
        print("pin-runtime: " + str(error), file=sys.stderr)
        sys.exit(1)
