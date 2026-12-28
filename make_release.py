#!/usr/bin/env python3
"""Готовит файлы GitHub-релиза из ../Frostlight-<версия>/ в dist/. Ничего не публикует.

Моды и паки берутся по официальным ссылкам Modrinth или CurseForge, в extras.zip
попадает только то, чего там нет.
"""
import hashlib
import json
import re
import shutil
import sys
import urllib.parse
import urllib.request
import zipfile
from pathlib import Path

REPO = "Anissimo/frostlight"
INSTALLER = "1.3.0"
SERVER = "100.93.117.49:25565"

here = Path(__file__).parent
root = here.parent
version = sys.argv[1]
# тег релиза отличается, когда меняется только установщик: make_release.py 2.6 v2.6.1
tag = sys.argv[2] if len(sys.argv) > 2 else f"v{version}"
release = root / f"Frostlight-{version}"
dist = here / "dist"
base = f"https://github.com/{REPO}/releases/download/{tag}"
headers = {"User-Agent": "frostlight-pack"}


def request(url, data=None, method=None):
    extra = {"Content-Type": "application/json"} if data else {}
    return urllib.request.urlopen(
        urllib.request.Request(url, data=data, headers={**headers, **extra}, method=method),
        timeout=90,
    )


manual = zipfile.ZipFile(release / f"Frostlight-{version}-Manual.zip")
curse = zipfile.ZipFile(release / f"Frostlight-{version}-CurseForge.zip")
manifest = json.loads(curse.read("manifest.json"))
neoforge = manifest["minecraft"]["modLoaders"][0]["id"].removeprefix("neoforge-")

tops = ("mods/", "resourcepacks/", "config/", "options.txt", "servers.dat")
files = {n: manual.read(n) for n in manual.namelist() if not n.endswith("/") and n.startswith(tops)}
print("вне установки:", sorted({n.split("/")[0] for n in manual.namelist() if not n.startswith(tops)}))
sha1 = {n: hashlib.sha1(b).hexdigest() for n, b in files.items()}
binary = [n for n in files if n.startswith(("mods/", "resourcepacks/"))]

found = json.load(
    request(
        "https://api.modrinth.com/v2/version_files",
        json.dumps({"hashes": [sha1[n] for n in binary], "algorithm": "sha1"}).encode(),
    )
)
urls = {}
for name in binary:
    for item in found.get(sha1[name], {}).get("files", []):
        if item["hashes"]["sha1"] == sha1[name]:
            urls[name] = item["url"]

ids = [f["fileID"] for f in manifest["files"]]
for name in [n for n in binary if n.startswith("mods/") and n not in urls]:
    for file_id in ids:
        url = (
            f"https://mediafilez.forgecdn.net/files/{file_id // 1000}/{file_id % 1000}/"
            + urllib.parse.quote(name.split("/", 1)[1])
        )
        try:
            with request(url, method="HEAD") as response:
                if int(response.headers["Content-Length"]) != len(files[name]):
                    continue
            if hashlib.sha1(request(url).read()).hexdigest() == sha1[name]:
                urls[name] = url
                break
        except urllib.error.HTTPError:
            continue

# Всё, что было в прошлых релизах и пропало из этого, установщик уберёт
retired = set()
for old in root.glob("Frostlight-*/Frostlight-*-Manual.zip"):
    retired |= {n for n in zipfile.ZipFile(old).namelist() if n.startswith("mods/") and n.endswith(".jar")}
retired -= set(files)

packs = []
match = re.search(rb"(?m)^resourcePacks:([^\r\n]*)", files.get("options.txt", b""))
if match:
    packs = json.loads(match[1])

shutil.rmtree(dist, ignore_errors=True)
dist.mkdir()
extras = [n for n in files if n not in urls]
with zipfile.ZipFile(dist / "extras.zip", "w", zipfile.ZIP_DEFLATED) as archive:
    for name in extras:
        archive.writestr(name, files[name])
shutil.copy2(release / f"Frostlight-{version}-CurseForge.zip", dist)

pack = {
    "schema": 1,
    "version": version,
    "minecraft": manifest["minecraft"]["version"],
    "neoforge": neoforge,
    "server": SERVER,
    "extras": f"{base}/extras.zip",
    "curseforgeZip": f"{base}/Frostlight-{version}-CurseForge.zip",
    "installer": INSTALLER,
    "installerPage": f"https://github.com/{REPO}/releases/latest",
    "files": [
        {
            "path": n,
            "url": urls.get(n, ""),
            "sha1": sha1[n],
            "policy": "managed" if n.startswith(("mods/", "resourcepacks/")) else "once",
        }
        for n in sorted(files)
    ],
    "retired": sorted(retired),
    "resourcePacks": packs,
}
(dist / "pack.json").write_text(json.dumps(pack, ensure_ascii=False, indent=1), encoding="utf-8")
print("name:", manifest["name"], "| файлов:", len(files), "| по ссылкам:", len(urls), "| retired:", len(retired))
print("моды и паки внутри extras.zip:", [n for n in extras if n in binary])
