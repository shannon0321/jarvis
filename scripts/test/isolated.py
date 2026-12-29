"""Run a script or web test without inheriting the invoking user's profile."""
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

sys.path.insert(0, str(Path(__file__).resolve().parent))
from server_test_env import clean_environment, set_go_build_environment, set_test_home  # noqa: E402


def environment(home, parent=None):
    source = os.environ if parent is None else parent
    child = clean_environment(source)
    if shutil.which("go", path=child.get("PATH")):
        set_go_build_environment(source, child)
    set_test_home(child, home)
    return child


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="pt-") as directory:
        sys.exit(subprocess.call(sys.argv[1:], env=environment(Path(directory).resolve())))
