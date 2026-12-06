import functools
import hashlib
import http.server
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys
import tarfile
import tempfile
import threading
import unittest
import zipfile

ROOT = Path(__file__).resolve().parents[1]
BINARIES = ("cfas", "workreg", "validator")


class ReleaseTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        temp = tempfile.TemporaryDirectory()
        cls.addClassCleanup(temp.cleanup)
        cls.temp = Path(temp.name)
        cls.release = cls.temp / "v0.0.0"
        subprocess.run(
            [sys.executable, ROOT / "scripts/prepare-release.py", cls.release], check=True
        )

    def test_release_assets(self):
        sums = (self.release / "SHA256SUMS").read_text().splitlines()
        checksums = {name: digest for digest, name in map(str.split, sums)}
        self.assertEqual(set(checksums), {"cfas-windows-amd64.zip", "cfas-linux-amd64.tar.gz"})
        for target, name, suffix in (
            ("windows", "cfas-windows-amd64.zip", ".exe"),
            ("linux", "cfas-linux-amd64.tar.gz", ""),
        ):
            with self.subTest(target=target):
                asset = self.release / name
                self.assertEqual(hashlib.sha256(asset.read_bytes()).hexdigest(), checksums[name])
                dest = self.temp / target
                dest.mkdir()
                if target == "windows":
                    with zipfile.ZipFile(asset) as archive:
                        self.assertEqual(set(archive.namelist()), {"LICENSE", *(b + suffix for b in BINARIES)})
                        archive.extractall(dest)
                else:
                    with tarfile.open(asset) as archive:
                        self.assertEqual(set(archive.getnames()), {"LICENSE", *BINARIES})
                        self.assertTrue(all(archive.getmember(b).mode & 0o111 for b in BINARIES))
                        archive.extractall(dest, filter="data")
                for binary in BINARIES:
                    metadata = subprocess.check_output(["go", "version", "-m", dest / (binary + suffix)], text=True)
                    self.assertIn(f"path\tgithub.com/evesfect/cfas/{binary}/cmd/{binary}", metadata)
                    self.assertIn(f"GOOS={target}", metadata)
                    self.assertIn("GOARCH=amd64", metadata)
        for name in ("install.ps1", "install.sh"):
            self.assertTrue((self.release / name).is_file())

    @unittest.skipUnless(platform.machine().lower() in ("amd64", "x86_64"), "installer smoke test requires x64")
    def test_host_installer(self):
        windows = sys.platform == "win32"
        if not windows and sys.platform != "linux":
            self.skipTest("installer smoke test requires Windows or Linux")
        serve = self.temp / "served"
        serve.mkdir()
        name = "cfas-windows-amd64.zip" if windows else "cfas-linux-amd64.tar.gz"
        installer = "install.ps1" if windows else "install.sh"
        for asset in (name, installer):
            shutil.copyfile(self.release / asset, serve / asset)
        server = http.server.ThreadingHTTPServer(
            ("127.0.0.1", 0), functools.partial(http.server.SimpleHTTPRequestHandler, directory=serve)
        )
        with server:
            thread = threading.Thread(target=server.serve_forever)
            thread.start()
            try:
                for valid in (False, True):
                    with self.subTest(valid_checksum=valid):
                        sums = (self.release / "SHA256SUMS").read_text() if valid else f"{'0' * 64}  {name}\n"
                        (serve / "SHA256SUMS").write_text(sums)
                        dest = self.temp / "install path"
                        env = dict(os.environ, CFAS_RELEASE_URL=f"http://127.0.0.1:{server.server_port}",
                                   CFAS_INSTALL_DIR=str(dest))
                        if windows:
                            args = ["powershell.exe", "-NoProfile", "-Command",
                                    'irm "$env:CFAS_RELEASE_URL/install.ps1" | iex']
                        else:
                            args = ["bash", "-o", "pipefail", "-c",
                                    'curl -fsSL "$CFAS_RELEASE_URL/install.sh" | sh']
                        installed = subprocess.run(args, env=env, capture_output=True, text=True, timeout=60)
                        if not valid:
                            self.assertNotEqual(installed.returncode, 0)
                            self.assertIn("SHA-256 mismatch", installed.stderr)
                            self.assertFalse(dest.exists())
                        else:
                            self.assertEqual(installed.returncode, 0, installed.stderr)
                            suffix = ".exe" if windows else ""
                            self.assertEqual({p.name for p in dest.iterdir()}, {b + suffix for b in BINARIES})
                            with tempfile.TemporaryDirectory() as repo:
                                result = subprocess.run([dest / ("cfas" + suffix), "init", "--owner", "tester", repo],
                                                        env=dict(env, PATH=str(dest) + os.pathsep + env["PATH"]),
                                                        capture_output=True, text=True, timeout=15)
                                self.assertEqual(result.returncode, 0, result.stderr)
                                self.assertTrue((Path(repo) / "cfas.yaml").is_file())
            finally:
                server.shutdown()
                thread.join()


if __name__ == "__main__":
    unittest.main()
