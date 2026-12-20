"""Write the verified release manifest used by each editor build."""
import hashlib
import json
from pathlib import Path
import subprocess
import sys

root = Path(__file__).resolve().parent
dist = root / "dist"
version = subprocess.check_output([dist / "writerly-lsp-darwin-arm64", "--version"], text=True).strip().split()[1]
hashes = {}
for line in (dist / "SHA256SUMS").read_text().splitlines():
    checksum, name = line.split()
    if hashlib.sha256((dist / name).read_bytes()).hexdigest() != checksum:
        sys.exit("Wrong digest for " + name)
    hashes[name] = checksum
if len(hashes) != 5:
    sys.exit("Incomplete release")
manifest = json.dumps({"version": "v" + version, "sha256": hashes}, indent=2, sort_keys=True) + "\n"
for directory in sys.argv[1:]:
    (Path(directory) / "server-release.json").write_text(manifest)
