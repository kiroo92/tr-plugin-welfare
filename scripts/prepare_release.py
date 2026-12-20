#!/usr/bin/env python3
"""prepare_release.py assembles Welfare Center release metadata and source assets.

The signed catalog retains previously accepted version records and adds one
stable version whose manifest and platform archives match the build output.
Archive hashes are checked before they become download metadata, and the source
snapshot comes from the checked-out commit used by the release workflow.

Signing happens through the SDK with the repository's existing secret. Public
key verification runs before publication, so a missing or different private key
cannot silently replace the installation source's trust identity. These commands
prepare local files; GitHub Release creation remains the workflow's final step.
"""

from __future__ import annotations

import argparse
import base64
from datetime import datetime, timezone
import hashlib
import json
from pathlib import Path
import shutil
import subprocess
import tempfile


# Release targets match the SDK's complete native package matrix and retain the
# published repository identity used by existing signed installation sources.
PLATFORMS = ("linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64", "windows/amd64")
REPOSITORY = "https://github.com/kiroo92/tr-plugin-welfare"


def prepare(previous_index: Path, destination: Path, version: str) -> None:
    """prepare creates one catalog entry and source snapshot for validated archives.

    Callers build and validate every platform before running this command from
    the release checkout. Existing versions retain their complete records, and a
    repeated version is rejected so published archive identities stay immutable.
    Each new artifact is checked against the packer's checksum before it enters
    the index. The packaged manifest must match HEAD and tracked source files
    must remain unchanged. Files remain local until signing and public-key
    verification succeed in subsequent workflow steps.
    """
    manifest_bytes = (destination / "plugin.json").read_bytes()
    manifest = json.loads(manifest_bytes)
    if manifest["version"] != version:
        raise ValueError("Release version differs from the packaged manifest")
    # Source archives come from HEAD. Require the same tracked manifest bytes and
    # an unchanged tracked checkout before attaching a source snapshot to packages.
    source_manifest = subprocess.check_output(["git", "show", "HEAD:plugin.json"])
    if source_manifest != manifest_bytes:
        raise ValueError("Packaged manifest does not match the release source commit")
    subprocess.run(["git", "diff", "--quiet", "HEAD", "--"], check=True)
    index = json.loads(previous_index.read_bytes())
    selected = [entry for entry in index["plugins"] if entry["id"] == manifest["id"]]
    if len(selected) != 1 or selected[0]["repository"] != REPOSITORY:
        raise ValueError("Previous catalog does not identify this plugin repository")
    plugin = selected[0]
    if any(entry["version"] == version for entry in plugin["versions"]):
        raise ValueError("Published plugin versions cannot be replaced")
    checksums = {}
    for line in (destination / "checksums.txt").read_text().splitlines():
        digest, name = line.split(None, 1)
        checksums[name.strip()] = digest
    base_url = f"{REPOSITORY}/releases/download/v{version}"
    artifacts = {}
    for platform in PLATFORMS:
        name = f"{manifest['id']}-{version}-{platform.replace('/', '-')}.tar.gz"
        path = destination / name
        digest = hashlib.sha256(path.read_bytes()).hexdigest()
        if checksums.get(name) != digest:
            raise ValueError(f"Archive checksum differs from the verified build: {name}")
        artifacts[platform] = {"url": f"{base_url}/{name}", "sha256": digest, "size": path.stat().st_size}
    published_at = datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")
    plugin["versions"].insert(0, {
        "version": version,
        "publishedAt": published_at,
        "prerelease": False,
        "yanked": False,
        "changelog": (
            "Daily check-in after a completed balance recharge this month. "
            "Earn a random daily reward and claim each bonus at 7, 14 and 30 check-ins before month-end. "
            "Requires TokenRouter-plugin-data 0.7.6 or later."
        ),
        "manifest": manifest,
        "manifestSha256": hashlib.sha256(manifest_bytes).hexdigest(),
        "artifacts": artifacts,
    })
    plugin["iconUrl"] = f"{base_url}/icon.svg"
    index["generatedAt"] = published_at
    (destination / "index.json").write_text(json.dumps(index, ensure_ascii=False, indent=2) + "\n")
    for source, name in [
        (Path("README.md"), "README.md"),
        (Path("assets/icon.svg"), "icon.svg"),
        (Path("index-public-key.txt"), "index-public-key.txt"),
    ]:
        shutil.copyfile(source, destination / name)
    source_zip = destination / f"tr-plugin-welfare-{version}-source.zip"
    subprocess.run(["git", "archive", "--format=zip", "--output", str(source_zip), "HEAD"], check=True)
    digest = hashlib.sha256(source_zip.read_bytes()).hexdigest()
    (destination / "source-sha256.txt").write_text(f"{digest}  {source_zip.name}\n")


def verify_signature(document: Path, signature: Path, public_key: Path) -> None:
    """verify_signature authenticates exact catalog bytes with the existing public key.

    The SDK writes a base64 Ed25519 signature. OpenSSL receives temporary DER
    public-key and binary signature files; no private signing material is read
    or retained by this command. An invalid signature stops publication.
    """
    key_bytes = base64.b64decode(public_key.read_text().strip(), validate=True)
    if len(key_bytes) != 32:
        raise ValueError("The catalog public key must contain 32 Ed25519 bytes")
    signature_bytes = base64.b64decode(signature.read_text().strip(), validate=True)
    if len(signature_bytes) != 64:
        raise ValueError("The catalog signature must contain 64 Ed25519 bytes")
    with tempfile.TemporaryDirectory(prefix="welfare-index-verify-") as temporary:
        key_path = Path(temporary) / "public.der"
        signature_path = Path(temporary) / "signature.bin"
        # The SubjectPublicKeyInfo prefix identifies Ed25519, allowing OpenSSL to
        # verify the same raw public key already configured by plugin operators.
        key_path.write_bytes(bytes.fromhex("302a300506032b6570032100") + key_bytes)
        signature_path.write_bytes(signature_bytes)
        subprocess.run([
            "openssl", "pkeyutl", "-verify", "-pubin", "-keyform", "DER",
            "-inkey", str(key_path), "-rawin", "-in", str(document),
            "-sigfile", str(signature_path),
        ], check=True)


def checksums(destination: Path) -> None:
    """checksums records the final public release files after catalog signing.

    The checksum list excludes itself and includes only regular files directly
    inside the release directory, keeping temporary signing inputs out of assets.
    """
    entries = []
    for path in sorted(destination.iterdir()):
        if path.is_file() and path.name != "checksums.txt":
            entries.append(f"{hashlib.sha256(path.read_bytes()).hexdigest()}  {path.name}")
    (destination / "checksums.txt").write_text("\n".join(entries) + "\n")


def main() -> None:
    """main selects local release preparation, signature verification, or checksum writing.

    Required paths belong to the caller's build workspace. Exceptions stop the
    command before the workflow can create or publish a GitHub Release.
    """
    parser = argparse.ArgumentParser()
    commands = parser.add_subparsers(dest="command", required=True)
    prepare_command = commands.add_parser("prepare")
    prepare_command.add_argument("--previous-index", required=True, type=Path)
    prepare_command.add_argument("--release-dir", required=True, type=Path)
    prepare_command.add_argument("--version", required=True)
    verify = commands.add_parser("verify")
    verify.add_argument("--document", required=True, type=Path)
    verify.add_argument("--signature", required=True, type=Path)
    verify.add_argument("--public-key", required=True, type=Path)
    checksum_command = commands.add_parser("checksums")
    checksum_command.add_argument("--release-dir", required=True, type=Path)
    args = parser.parse_args()
    if args.command == "prepare":
        prepare(args.previous_index, args.release_dir, args.version)
    elif args.command == "verify":
        verify_signature(args.document, args.signature, args.public_key)
    else:
        checksums(args.release_dir)


if __name__ == "__main__":
    main()
