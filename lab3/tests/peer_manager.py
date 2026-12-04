import os
import shutil
import socket
import subprocess
import threading
import time
from typing import List

LAB3_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
GO_DIR = os.path.join(LAB3_DIR, "go")
CSHARP_DIR = os.path.join(LAB3_DIR, "csharp")


def find_dotnet() -> str:
    candidates = [os.path.expanduser("~/.dotnet/dotnet"), shutil.which("dotnet")]
    for path in candidates:
        if not path or not os.path.isfile(path):
            continue
        if os.path.isdir(os.path.join(os.path.dirname(path), "sdk")) or os.path.isdir("/usr/share/dotnet/sdk"):
            return path
    for path in candidates:
        if path and os.path.isfile(path):
            return path
    raise RuntimeError("dotnet CLI not found in ~/.dotnet/dotnet or PATH")


def alloc_free_udp_port() -> int:
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.bind(("0.0.0.0", 0))
    port = sock.getsockname()[1]
    sock.close()
    return port


def build_go_binary(work_dir: str) -> str:
    bin_path = os.path.join(work_dir, "go-chat")
    res = subprocess.run(
        ["go", "build", "-o", bin_path, "."],
        cwd=GO_DIR,
        capture_output=True,
        text=True,
    )
    if res.returncode != 0:
        raise RuntimeError(f"go build failed:\n{res.stderr}")
    return bin_path


def dotnet_env() -> dict:
    dotnet = find_dotnet()
    env = dict(os.environ)
    dotnet_dir = os.path.dirname(dotnet)
    if not env.get("DOTNET_ROOT") or not os.path.isdir(os.path.join(env["DOTNET_ROOT"], "sdk")):
        env["DOTNET_ROOT"] = dotnet_dir
    if dotnet_dir not in env.get("PATH", ""):
        env["PATH"] = dotnet_dir + os.pathsep + env.get("PATH", "")
    return env


def build_csharp_binary(work_dir: str) -> str:
    dotnet = find_dotnet()
    out_dir = os.path.join(work_dir, "cs_out")
    res = subprocess.run(
        [dotnet, "build", "LanChat.csproj", "-c", "Release", "-o", out_dir],
        cwd=CSHARP_DIR,
        env=dotnet_env(),
        capture_output=True,
        text=True,
    )
    if res.returncode != 0:
        raise RuntimeError(f"dotnet build failed:\n{res.stdout}\n{res.stderr}")
    return os.path.join(out_dir, "LanChat")


class PeerProcess:
    """Manages a Go or C# chat peer subprocess for integration testing."""

    def __init__(self, cmd: List[str], name: str, port: int, work_dir: str, env: dict = None):
        self.name = name
        self.port = port
        self.work_dir = work_dir
        self.log_path = os.path.join(work_dir, f"chat_{name}_{port}.log")
        self.lines: List[str] = []
        self._lock = threading.Lock()
        self.proc = subprocess.Popen(
            cmd,
            cwd=work_dir,
            env=env,
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            text=True,
            bufsize=1,
        )
        self._reader = threading.Thread(target=self._read_stdout, daemon=True)
        self._reader.start()

    @classmethod
    def spawn_go(cls, go_bin: str, name: str, port: int, passphrase: str, work_dir: str) -> "PeerProcess":
        return cls([go_bin, name, str(port), passphrase, "127.255.255.255"], name, port, work_dir)

    @classmethod
    def spawn_csharp(cls, cs_bin: str, name: str, port: int, passphrase: str, work_dir: str) -> "PeerProcess":
        return cls([cs_bin, name, str(port), passphrase, "127.255.255.255"], name, port, work_dir, env=dotnet_env())

    def _read_stdout(self) -> None:
        assert self.proc.stdout is not None
        for line in self.proc.stdout:
            with self._lock:
                self.lines.append(line.rstrip("\r\n"))

    def output_text(self) -> str:
        with self._lock:
            return "\n".join(self.lines)

    def wait_for(self, substring: str, timeout: float = 4.0) -> str:
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            with self._lock:
                for line in self.lines:
                    if substring in line:
                        return line
            if self.proc.poll() is not None:
                time.sleep(0.05)
                with self._lock:
                    for line in self.lines:
                        if substring in line:
                            return line
                raise AssertionError(
                    f"Peer {self.name} exited ({self.proc.returncode}) before seeing {substring!r}.\n"
                    f"Output:\n{self.output_text()}"
                )
            time.sleep(0.02)
        raise AssertionError(
            f"Timed out waiting for {self.name} to print {substring!r}.\nOutput:\n{self.output_text()}"
        )

    def wait_exit(self, timeout: float = 3.0) -> int:
        return self.proc.wait(timeout=timeout)

    def send_cmd(self, text: str) -> None:
        assert self.proc.stdin is not None
        self.proc.stdin.write(text + "\n")
        self.proc.stdin.flush()

    def unicast_port(self) -> int:
        line = self.wait_for("* Joined as ")
        marker = "unicast "
        start = line.index(marker) + len(marker)
        ep = line[start:].split(",", 1)[0]
        return int(ep.rsplit(":", 1)[1])

    def log_text(self) -> str:
        if not os.path.exists(self.log_path):
            return ""
        with open(self.log_path, "r", encoding="utf-8") as f:
            return f.read()

    def stop(self) -> None:
        if self.proc.poll() is None:
            self.proc.terminate()
            try:
                self.proc.wait(timeout=1.5)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                self.proc.wait()
        self._reader.join(timeout=1.0)
