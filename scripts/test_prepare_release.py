"""test_prepare_release.py protects published identities while preparing local assets.

Temporary Git repositories and archive fixtures exercise source snapshots,
retained catalog entries, and checksum rejection. Tests use no GitHub credentials
and cannot create or replace an external release.
"""

import copy
import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
import zipfile

import prepare_release


class ReleasePreparationTests(unittest.TestCase):
    """ReleasePreparationTests verifies immutable prior releases and verified new assets."""

    def setUp(self):
        """setUp creates one local release checkout and five deterministic archive fixtures.

        Cleanup restores the caller's directory before removing the temporary
        repository. The archive contents test metadata preparation; SDK package
        validation runs separately over the real compiled installation archives.
        """
        original = Path.cwd()
        temporary = tempfile.TemporaryDirectory(prefix="welfare-release-test-")
        self.addCleanup(temporary.cleanup)
        self.addCleanup(os.chdir, original)
        self.root = Path(temporary.name)  # temporary fixture directory
        os.chdir(self.root)
        for args in [
            ["git", "init", "-b", "main"],
            ["git", "config", "user.name", "Release test"],
            ["git", "config", "user.email", "release@example.invalid"],
            ["git", "config", "core.autocrlf", "false"],
        ]:
            subprocess.run(args, check=True, capture_output=True)
        Path("README.md").write_bytes(b"Release fixture\n")
        Path("assets").mkdir()
        Path("assets/icon.svg").write_text("<svg/>\n")
        Path("index-public-key.txt").write_text("fixture-public-key\n")
        self.destination = Path("release")  # prepared release directory
        self.destination.mkdir()
        self.manifest = {"id": "tokenflux.welfare", "version": "0.1.8"}  # packaged plugin identity
        Path("plugin.json").write_text(json.dumps(self.manifest))
        (self.destination / "plugin.json").write_text(json.dumps(self.manifest))
        subprocess.run(["git", "add", "README.md", "assets", "index-public-key.txt", "plugin.json"], check=True, capture_output=True)
        subprocess.run(["git", "commit", "-m", "test: release fixture"], check=True, capture_output=True)
        checksums = []
        for platform in prepare_release.PLATFORMS:
            name = f"tokenflux.welfare-0.1.8-{platform.replace('/', '-')}.tar.gz"
            path = self.destination / name
            path.write_bytes(platform.encode())
            checksums.append(f"{hashlib.sha256(path.read_bytes()).hexdigest()}  {name}")
        (self.destination / "checksums.txt").write_text("\n".join(checksums) + "\n")
        self.previous = {  # accepted catalog metadata
            "schemaVersion": 1,
            "name": "Welfare source",
            "plugins": [{
                "id": "tokenflux.welfare",
                "repository": prepare_release.REPOSITORY,
                "versions": [{"version": "0.1.7", "manifestSha256": "accepted-identity"}],
            }],
        }
        self.previous_path = Path("previous.json")  # baseline catalog path
        self.previous_path.write_text(json.dumps(self.previous))

    def test_prior_version_and_source_commit_are_preserved(self):
        """Preparing a new release retains every prior accepted catalog record.

        The source archive comes from HEAD, and all five new download identities
        match the archives checked before metadata preparation.
        """
        prepare_release.prepare(self.previous_path, self.destination, "0.1.8")
        result = json.loads((self.destination / "index.json").read_text())
        versions = result["plugins"][0]["versions"]
        self.assertEqual(versions[1:], self.previous["plugins"][0]["versions"])
        self.assertEqual(set(versions[0]["artifacts"]), set(prepare_release.PLATFORMS))
        with zipfile.ZipFile(self.destination / "tr-plugin-welfare-0.1.8-source.zip") as source:
            self.assertEqual(source.read("README.md"), b"Release fixture\n")

    def test_modified_archive_cannot_enter_the_catalog(self):
        """An archive changed after SDK verification fails metadata preparation.

        The publisher must detect its mismatch before creating a catalog that
        advertises a different installation identity from the verified package.
        """
        path = self.destination / "tokenflux.welfare-0.1.8-linux-amd64.tar.gz"
        path.write_bytes(b"unexpected replacement")
        with self.assertRaisesRegex(ValueError, "Archive checksum differs"):
            prepare_release.prepare(self.previous_path, self.destination, "0.1.8")
        self.assertFalse((self.destination / "index.json").exists())

    def test_existing_version_cannot_be_replaced(self):
        """An existing version blocks preparation before its catalog can be replaced.

        Installation sources rely on the first accepted archive identity for a
        version, including when publication resumes after an interrupted attempt.
        """
        previous = copy.deepcopy(self.previous)
        previous["plugins"][0]["versions"][0]["version"] = "0.1.8"
        self.previous_path.write_text(json.dumps(previous))
        with self.assertRaisesRegex(ValueError, "cannot be replaced"):
            prepare_release.prepare(self.previous_path, self.destination, "0.1.8")

    def test_packaged_manifest_must_match_the_source_commit(self):
        """A manifest changed after the source commit cannot describe a release.

        The publisher compares the exact packaged bytes with HEAD before writing
        catalog metadata, keeping source downloads aligned with installation assets.
        """
        (self.destination / "plugin.json").write_text(json.dumps(self.manifest, indent=2))
        with self.assertRaisesRegex(ValueError, "does not match"):
            prepare_release.prepare(self.previous_path, self.destination, "0.1.8")
        self.assertFalse((self.destination / "index.json").exists())


if __name__ == "__main__":
    unittest.main()
