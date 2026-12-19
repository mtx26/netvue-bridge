"""Version and image tags of a published build, from the Git ref that triggered it.

Usage: image_tags.py <ref> <sha>; prints version=… and tags=… (GITHUB_OUTPUT).

- refs/heads/main: development channel, `edge`, version <commit>. No tag per commit:
  the Publish summary gives each build's digest.
- refs/tags/vX.Y.Z: stable channel, `X.Y.Z`, version X.Y.Z, only if X.Y.Z is the
  integration's manifest version and the commit is on origin/main; `latest` too
  unless a higher version tag exists (an older tag's rerun keeps it).
Any other ref publishes nothing: the script fails.
"""

import json
from pathlib import Path
import re
import subprocess
import sys

MANIFEST = Path("custom_components/netvue_bridge/manifest.json")


def image_tags(ref: str, sha: str, root: Path = Path(".")) -> tuple[str, list[str]]:
    if not re.fullmatch(r"[0-9a-f]{40}", sha):
        raise ValueError(f"not a commit: {sha!r}")
    if ref == "refs/heads/main":
        return sha, ["edge"]
    version = ref.removeprefix("refs/tags/v")
    if version == ref or not _semver(version):
        raise ValueError(f"{ref} is neither main nor a vX.Y.Z tag")
    manifest = json.loads((root / MANIFEST).read_text())["version"]
    if manifest != version:
        raise ValueError(f"tag v{version} differs from the manifest version {manifest}")
    on_main = subprocess.run(["git", "merge-base", "--is-ancestor", sha, "origin/main"],
                             cwd=root, check=False).returncode == 0
    if not on_main:
        raise ValueError(f"tag v{version} is not on origin/main")
    released = subprocess.run(["git", "tag", "--list", "v*.*.*"], cwd=root, check=True,
                              capture_output=True, text=True).stdout.split()
    newest = max((_semver(tag[1:]) for tag in released if _semver(tag[1:])), default=())
    return version, [version] + (["latest"] if _semver(version) >= newest else [])


def _semver(version: str) -> tuple[int, ...]:
    match = re.fullmatch(r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)", version)
    return tuple(map(int, match.groups())) if match else ()


if __name__ == "__main__":
    try:
        version, tags = image_tags(sys.argv[1], sys.argv[2])
    except (IndexError, ValueError) as exc:
        sys.exit(f"image_tags: {exc}")
    print(f"version={version}")
    print(f"tags={' '.join(tags)}")
