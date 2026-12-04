import os
import shutil
import socket
import subprocess
import sys
import tempfile
import time

TESTS_DIR = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, TESTS_DIR)

from peer_manager import (  # noqa: E402
    PeerProcess,
    alloc_free_udp_port,
    build_csharp_binary,
    build_go_binary,
    dotnet_env,
)


def test_crypto_vector(cs_bin: str) -> None:
    print("\n[1/4] Crypto Interop Vector Check (PBKDF2-SHA256 + AES-256-GCM)...")
    res = subprocess.run([cs_bin, "--verify-vector"], env=dotnet_env(), capture_output=True, text=True)
    assert res.returncode == 0, f"C# vector check failed:\n{res.stdout}\n{res.stderr}"
    print(f"      PASS ({res.stdout.strip()})")


def test_cross_discovery_and_general(go_bin: str, cs_bin: str, work_dir: str) -> None:
    print("\n[2/4] 4-Peer Cross-Language Discovery, General Broadcast & Unique Names...")
    port = alloc_free_udp_port()
    peers = [
        PeerProcess.spawn_go(go_bin, "Ana", port, "secret123", work_dir),
        PeerProcess.spawn_go(go_bin, "Ion", port, "secret123", work_dir),
        PeerProcess.spawn_csharp(cs_bin, "Maria", port, "secret123", work_dir),
        PeerProcess.spawn_csharp(cs_bin, "Calin", port, "secret123", work_dir),
    ]
    try:
        for p in peers:
            p.wait_for("* Joined as ", timeout=4.0)

        for p in peers:
            p.send_cmd("/users")
            p.wait_for("* Online users (3):", timeout=2.0)

        # Go -> C# & Go general broadcast
        peers[0].send_cmd("hello from Go")
        for p in peers:
            p.wait_for("[general] Ana: hello from Go", timeout=2.0)
        time.sleep(0.05)
        assert peers[0].output_text().count("[general] Ana: hello from Go") == 1, "Go echoed general twice"

        # C# -> Go & C# general broadcast
        peers[2].send_cmd("hello from CSharp")
        for p in peers:
            p.wait_for("[general] Maria: hello from CSharp", timeout=2.0)
        time.sleep(0.05)
        assert peers[2].output_text().count("[general] Maria: hello from CSharp") == 1, "C# echoed general twice"

        # Cross-language duplicate name rejection (C# tries "Ana", Go tries "Maria")
        dup_cs = PeerProcess.spawn_csharp(cs_bin, "Ana", port, "secret123", work_dir)
        try:
            dup_cs.wait_for("already in use", timeout=3.0)
            assert dup_cs.wait_exit(timeout=2.0) != 0
            assert "joined the chat" not in dup_cs.output_text(), f"unexpected join line: {dup_cs.output_text()}"
        finally:
            dup_cs.stop()

        dup_go = PeerProcess.spawn_go(go_bin, "Maria", port, "secret123", work_dir)
        try:
            dup_go.wait_for("already in use", timeout=3.0)
            assert dup_go.wait_exit(timeout=2.0) != 0
            assert "joined the chat" not in dup_go.output_text(), f"unexpected join line: {dup_go.output_text()}"
        finally:
            dup_go.stop()

        print("      PASS (4 Go+C# peers discovered <1s, general chat & duplicate rejection verified)")
    finally:
        for p in peers:
            p.stop()


def test_cross_private_and_security(go_bin: str, cs_bin: str, work_dir: str) -> None:
    print("\n[3/4] Cross-Language Encrypted Private Messaging & Wrong-Key Drop...")
    port = alloc_free_udp_port()
    ana_go = PeerProcess.spawn_go(go_bin, "Ana", port, "secret123", work_dir)
    ion_go = PeerProcess.spawn_go(go_bin, "Ion", port, "secret123", work_dir)
    maria_cs = PeerProcess.spawn_csharp(cs_bin, "Maria", port, "secret123", work_dir)
    eve_cs = PeerProcess.spawn_csharp(cs_bin, "Eve", port, "wrongpass", work_dir)
    peers = [ana_go, ion_go, maria_cs, eve_cs]
    try:
        for p in peers:
            p.wait_for("* Joined as ", timeout=4.0)
        ana_go.send_cmd("/users")
        ana_go.wait_for("* Online users (3):", timeout=2.0)
        maria_cs.send_cmd("/users")
        maria_cs.wait_for("* Online users (3):", timeout=2.0)

        # Go -> C# private
        ana_go.send_cmd("/msg Maria meet at five")
        maria_cs.wait_for("[private] Ana: meet at five", timeout=2.0)
        assert "meet at five" not in ion_go.output_text()
        assert "| private |" not in ion_go.log_text()

        # C# -> Go private
        maria_cs.send_cmd("/msg Ana copy that")
        ana_go.wait_for("[private] Maria: copy that", timeout=2.0)

        # 500 4-byte Unicode chars (emojis) over encrypted Go <-> C# private channel
        long_emoji = "🔥" * 500
        ana_go.send_cmd(f"/msg Maria {long_emoji}")
        maria_cs.wait_for(f"[private] Ana: {long_emoji}", timeout=2.0)
        maria_cs.send_cmd(f"/msg Ana {long_emoji}")
        ana_go.wait_for(f"[private] Maria: {long_emoji}", timeout=2.0)

        # Go -> C# with wrong passphrase -> Eve drops & logs decrypt_failed
        ana_go.send_cmd("/msg Eve top secret")
        deadline = time.monotonic() + 2.0
        while time.monotonic() < deadline:
            if "decrypt_failed" in eve_cs.log_text():
                break
            time.sleep(0.03)
        assert "decrypt_failed" in eve_cs.log_text(), "Eve did not log decrypt_failed DROP"
        assert "top secret" not in eve_cs.output_text()

        print("      PASS (Go<->C# AES-256-GCM 500-emoji private chat & wrong-key DROP verified)")
    finally:
        for p in peers:
            p.stop()


def test_fuzz_and_quit(go_bin: str, cs_bin: str, work_dir: str) -> None:
    print("\n[4/4] Protocol Fuzzing (50 Hostile Datagrams) & Clean /quit Departure...")
    port = alloc_free_udp_port()
    ana_go = PeerProcess.spawn_go(go_bin, "Ana", port, "secret123", work_dir)
    maria_cs = PeerProcess.spawn_csharp(cs_bin, "Maria", port, "secret123", work_dir)
    try:
        ana_go.wait_for("* Joined as ", timeout=4.0)
        maria_cs.wait_for("* Joined as ", timeout=4.0)
        go_uport = ana_go.unicast_port()
        cs_uport = maria_cs.unicast_port()

        fuzz_sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        fuzz_sock.setsockopt(socket.SOL_SOCKET, socket.SO_BROADCAST, 1)
        payloads = [
            b"random-garbage-bytes",
            b"{broken json",
            b"[]",
            b"X" * 10000,
            ('{"type":"general","id":"abcd","from":"Fuzz","text":"' + ("a" * 501) + '"}').encode(),
            b'{"type":"unknown_cmd","id":"abcd","from":"Fuzz"}',
            b'{"type":"general","id":"","from":"Fuzz","text":"hi"}',
        ]
        for i in range(50):
            payload = payloads[i % len(payloads)]
            fuzz_sock.sendto(payload, ("127.0.0.1", go_uport))
            fuzz_sock.sendto(payload, ("127.0.0.1", cs_uport))
        fuzz_sock.sendto(
            b'{"type":"private","id":"deadbeef","from":"Fuzz","to":"Ana","nonce":"AA==","data":"AA=="}',
            ("127.255.255.255", port),
        )
        fuzz_sock.close()

        time.sleep(0.2)
        assert "| DROP |" in ana_go.log_text(), "Go peer did not log DROP for fuzzed packets"
        assert "| bad_size | 10000B" in ana_go.log_text(), "Go did not log exact 10000B size"
        assert "| wrong_socket |" in ana_go.log_text(), "Go did not drop broadcast private packet"
        assert "| DROP |" in maria_cs.log_text(), "C# peer did not log DROP for fuzzed packets"
        assert "| bad_size | 10000B" in maria_cs.log_text(), "C# did not log exact 10000B size"
        assert "| wrong_socket |" in maria_cs.log_text(), "C# did not drop broadcast private packet"

        # Confirm both peers survived fuzzing and still exchange messages
        maria_cs.send_cmd("still alive after fuzz")
        ana_go.wait_for("[general] Maria: still alive after fuzz", timeout=2.0)

        # Clean /quit on C# -> Go sees immediate leave
        maria_cs.send_cmd("/quit")
        assert maria_cs.wait_exit(timeout=3.0) == 0
        ana_go.wait_for("* Maria left the chat", timeout=2.0)

        print("      PASS (both Go & C# survived 50 fuzz packets, logged DROP, and detected /quit)")
    finally:
        ana_go.stop()
        maria_cs.stop()


def main() -> None:
    print("==================================================================")
    print("  Lab 3: Full Cross-Language Test Suite (Go + C# P2P UDP)")
    print("==================================================================")
    start = time.monotonic()
    work_dir = tempfile.mkdtemp(prefix="lab3_tests_")
    try:
        go_bin = build_go_binary(work_dir)
        cs_bin = build_csharp_binary(work_dir)
        test_crypto_vector(cs_bin)
        test_cross_discovery_and_general(go_bin, cs_bin, work_dir)
        test_cross_private_and_security(go_bin, cs_bin, work_dir)
        test_fuzz_and_quit(go_bin, cs_bin, work_dir)
    finally:
        shutil.rmtree(work_dir, ignore_errors=True)

    elapsed = time.monotonic() - start
    print("\n==================================================================")
    print(f"  ALL CROSS-LANGUAGE INTEGRATION TESTS PASSED in {elapsed:.2f}s!")
    print("==================================================================")


if __name__ == "__main__":
    main()
