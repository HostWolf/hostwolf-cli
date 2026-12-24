#!/usr/bin/env python3
"""Builds the npm and PyPI packages for hostwolf-cli from the GitHub release assets.

    python3 build.py 0.1.56 OUTDIR

The binaries are downloaded from the release and verified against its SHA256SUMS, so the
registry packages hold exactly the bytes published on GitHub. Output:
    OUTDIR/npm/<package dirs>   (publish the platform packages first, then cli)
    OUTDIR/wheels/*.whl
"""
import base64, hashlib, io, json, os, shutil, sys, tarfile, urllib.request, zipfile

VERSION, OUT = sys.argv[1], os.path.abspath(sys.argv[2])
HERE = os.path.dirname(os.path.abspath(__file__))
BASE = f"https://github.com/HostWolf/hostwolf-cli/releases/download/v{VERSION}"
DESC = "The Hostwolf command-line tool: deploy apps, follow logs and manage databases, volumes and servers from your terminal."
# (release os_arch, npm os, npm cpu, wheel platform tags)
TARGETS = [
    ("linux_amd64", "linux", "x64", ["manylinux2014_x86_64", "musllinux_1_1_x86_64"]),
    ("linux_arm64", "linux", "arm64", ["manylinux2014_aarch64", "musllinux_1_1_aarch64"]),
    ("darwin_amd64", "darwin", "x64", ["macosx_10_12_x86_64"]),
    ("darwin_arm64", "darwin", "arm64", ["macosx_11_0_arm64"]),
    ("windows_amd64", "win32", "x64", ["win_amd64"]),
    ("windows_arm64", "win32", "arm64", ["win_arm64"]),
]

def fetch(name):
    with urllib.request.urlopen(f"{BASE}/{name}") as r:
        return r.read()

sums = {l.split()[1]: l.split()[0] for l in fetch("SHA256SUMS").decode().splitlines() if l.strip()}

def extract(os_arch):
    ext = "zip" if os_arch.startswith("windows") else "tar.gz"
    name = f"hostwolf-cli_{VERSION}_{os_arch}.{ext}"
    data = fetch(name)
    if hashlib.sha256(data).hexdigest() != sums[name]:
        sys.exit(f"checksum mismatch for {name}")
    files = {}
    if ext == "zip":
        with zipfile.ZipFile(io.BytesIO(data)) as z:
            for n in z.namelist():
                if not n.endswith("/"): files[os.path.basename(n)] = z.read(n)
    else:
        with tarfile.open(fileobj=io.BytesIO(data)) as t:
            for m in t.getmembers():
                if m.isfile(): files[os.path.basename(m.name)] = t.extractfile(m).read()
    return files

def write(path, data, mode=0o644):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "wb") as f: f.write(data if isinstance(data, bytes) else data.encode())
    os.chmod(path, mode)

shutil.rmtree(OUT, ignore_errors=True)
readme_npm = open(f"{HERE}/README.npm.md").read()
readme_pypi = open(f"{HERE}/README.pypi.md").read()
launcher = open(f"{HERE}/npm-launcher.js").read()
common = {"license": "MIT", "homepage": "https://app.hostwolf.net/developers/cli",
          "repository": {"type": "git", "url": "git+https://github.com/HostWolf/hostwolf-cli.git"},
          "bugs": {"url": "https://github.com/HostWolf/hostwolf-cli/issues", "email": "support@hostwolf.net"},
          "author": "Kewlify LLC <support@hostwolf.net>", "publishConfig": {"access": "public"}}
opt = {}

# ---- npm platform packages + wheels
for os_arch, nos, ncpu, wtags in TARGETS:
    f = extract(os_arch)
    exe = "hostwolf.exe" if nos == "win32" else "hostwolf"
    binary, lic = f[exe], f["LICENSE"]
    name = f"@hostwolf/cli-{nos}-{ncpu}"
    opt[name] = VERSION
    d = f"{OUT}/npm/cli-{nos}-{ncpu}"
    write(f"{d}/bin/{exe}", binary, 0o755)
    write(f"{d}/LICENSE", lic)
    write(f"{d}/README.md", f"# {name}\n\n{DESC}\n\nThis is the prebuilt `hostwolf` binary for {nos}/{ncpu}. "
          "Install [`@hostwolf/cli`](https://www.npmjs.com/package/@hostwolf/cli) instead; it selects this package automatically. "
          "The binary is the same file as [GitHub Release v" + VERSION + "](https://github.com/HostWolf/hostwolf-cli/releases/tag/v" + VERSION + ").\n")
    write(f"{d}/package.json", json.dumps({"name": name, "version": VERSION, "description": DESC, "os": [nos], "cpu": [ncpu],
          "files": ["bin", "LICENSE", "README.md"], "keywords": ["hostwolf", "cli"], **common}, indent=2) + "\n")

    # wheel
    pkg = "hostwolf_cli"; dist = f"{pkg}-{VERSION}.dist-info"
    init = f'''"""Hostwolf command-line tool: starts the bundled prebuilt binary."""
from .__main__ import main

__all__ = ["main"]
__version__ = "{VERSION}"
'''
    main = '''import os
import subprocess
import sys


def _binary():
    name = "hostwolf.exe" if sys.platform == "win32" else "hostwolf"
    return os.path.join(os.path.dirname(os.path.abspath(__file__)), "bin", name)


def main():
    exe = _binary()
    if not os.path.isfile(exe):
        sys.exit("hostwolf: the bundled binary is missing; reinstall the package")
    try:
        os.chmod(exe, 0o755)
    except OSError:
        pass
    args = [exe] + sys.argv[1:]
    if sys.platform == "win32":
        sys.exit(subprocess.call(args))
    os.execv(exe, args)


if __name__ == "__main__":
    main()
'''
    classifiers = ["Development Status :: 4 - Beta", "Environment :: Console", "Intended Audience :: Developers",
                   "License :: OSI Approved :: MIT License",
                   "Operating System :: MacOS", "Operating System :: Microsoft :: Windows", "Operating System :: POSIX :: Linux",
                   "Programming Language :: Python :: 3"]
    urls = {"Homepage": "https://hostwolf.net", "Documentation": "https://app.hostwolf.net/developers/cli",
            "Repository": "https://github.com/HostWolf/hostwolf-cli", "Issues": "https://github.com/HostWolf/hostwolf-cli/issues",
            "Changelog": "https://github.com/HostWolf/hostwolf-cli/blob/main/CHANGELOG.md",
            "Releases": "https://github.com/HostWolf/hostwolf-cli/releases", "npm": "https://www.npmjs.com/package/@hostwolf/cli"}
    meta = "Metadata-Version: 2.1\nName: hostwolf-cli\nVersion: %s\nSummary: %s\nKeywords: hostwolf,cli,deploy,paas\n" % (VERSION, DESC)
    meta += "Author-email: Kewlify LLC <support@hostwolf.net>\nLicense: MIT\n"
    meta += "".join(f"Classifier: {c}\n" for c in classifiers) + "".join(f"Project-URL: {k}, {v}\n" for k, v in urls.items())
    meta += "Requires-Python: >=3.8\nDescription-Content-Type: text/markdown\nLicense-File: LICENSE\n\n" + readme_pypi
    wheel = "Wheel-Version: 1.0\nGenerator: hostwolf-cli packaging/build.py\nRoot-Is-Purelib: false\n" + "".join(f"Tag: py3-none-{t}\n" for t in wtags)
    entries = {f"{pkg}/__init__.py": (init.encode(), 0o644), f"{pkg}/__main__.py": (main.encode(), 0o644),
               f"{pkg}/bin/{exe}": (binary, 0o755), f"{dist}/METADATA": (meta.encode(), 0o644), f"{dist}/WHEEL": (wheel.encode(), 0o644),
               f"{dist}/entry_points.txt": (b"[console_scripts]\nhostwolf = hostwolf_cli:main\nhostwolf-cli = hostwolf_cli:main\n", 0o644),
               f"{dist}/top_level.txt": (b"hostwolf_cli\n", 0o644),
               f"{dist}/licenses/LICENSE": (lic, 0o644)}
    record = "".join("%s,sha256=%s,%d\n" % (n, base64.urlsafe_b64encode(hashlib.sha256(b).digest()).rstrip(b"=").decode(), len(b)) for n, (b, _) in entries.items())
    record += f"{dist}/RECORD,,\n"
    entries[f"{dist}/RECORD"] = (record.encode(), 0o644)
    os.makedirs(f"{OUT}/wheels", exist_ok=True)
    wname = f"{pkg}-{VERSION}-py3-none-{'.'.join(wtags)}.whl"
    with zipfile.ZipFile(f"{OUT}/wheels/{wname}", "w", zipfile.ZIP_DEFLATED) as z:
        for n, (b, mode) in entries.items():
            zi = zipfile.ZipInfo(n, date_time=(2026, 12, 20, 0, 0, 0)); zi.external_attr = (0o100000 | mode) << 16; zi.compress_type = zipfile.ZIP_DEFLATED
            z.writestr(zi, b)
    print("built", wname)

# ---- npm main package
d = f"{OUT}/npm/cli"
write(f"{d}/bin/hostwolf.js", launcher, 0o755)
write(f"{d}/README.md", readme_npm); write(f"{d}/LICENSE", lic)
write(f"{d}/package.json", json.dumps({"name": "@hostwolf/cli", "version": VERSION, "description": DESC,
      "bin": {"hostwolf": "bin/hostwolf.js"}, "optionalDependencies": opt, "engines": {"node": ">=16"},
      "files": ["bin", "README.md", "LICENSE"],
      "keywords": ["hostwolf", "cli", "deploy", "paas"], **common}, indent=2) + "\n")
print("built npm packages in", f"{OUT}/npm")
