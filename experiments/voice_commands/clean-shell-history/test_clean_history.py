import json

import clean_history
from clean_history import Scrubber, clean, parse, segment


def test_zsh_extended_multiline_and_metafied():
    # "é" is 0xC3 0xA9; zsh stores 0xA9 as 0x83 0x89.
    raw = (
        b": 1700000000:0;ls\n"
        b": 1700000001:0;gcloud compute ssh \\\\\n  --zone=a\n"
        b": 1700000002:0;cd caf\xc3\x83\x89\n"
        b": 1700000003:0;psql -c 'SELECT 1\n  FROM t'\n"
    )
    assert parse(raw) == [
        "ls",
        "gcloud compute ssh \\\n  --zone=a",
        "cd café",
        "psql -c 'SELECT 1\n  FROM t'",
    ]


def test_zsh_command_ending_in_backslash_keeps_the_next_entry_apart():
    raw = b": 1700000000:0;command rm \\\n: 1700000001:0;ls\n"
    assert parse(raw) == ["command rm \\", "ls"]


def test_bash_with_timestamps():
    assert parse(b"#1700000000\ngit status\n\n#1700000001\nls -a\n") == [
        "git status",
        "ls -a",
    ]


def scrub(command, drop=()):
    return Scrubber("alice", "laptop", list(drop))(command)


def test_drops_secrets():
    for command in [
        "export OPENAI_API_KEY=abc",
        "curl -H 'Authorization: Bearer x' https://example.com",
        "git clone https://bob:hunter2@example.com/r.git",
        "gh auth login --with-token ghp_abcdefghijklmnopqrstuvwx",
        "aws configure set key AKIAIOSFODNN7EXAMPLE1",
        "echo Zm9vYmFyYmF6cXV4MTIzNDU2Nzg5MA",
        "curl https://api.example.com/?k=3f2a9c0e1b7d4e6f8a9b0c1d2e3f4a5b",
    ]:
        assert scrub(command) is None, command


def test_multi_line_commands_segment_back_out_of_a_plain_file():
    commands = [
        "ls",
        "gcloud compute ssh \\\n  --zone=a",
        "psql -c 'SELECT 1\n  FROM t'",
        'git commit -m "Fix it.\n\nIt\'s done."',
        "cat log |\n  grep error &&\n  echo found",
        "for f in *; do\n  echo $f\ndone",
        "echo $(\n  date\n)",
        "cd ..",
    ]
    assert all(scrub(c) == c for c in commands)
    assert segment("".join(c + "\n" for c in commands)) == commands


def test_drops_commands_that_would_swallow_the_next_one():
    # Each would join the line after it when the file is read back.
    assert scrub("vim it's") is None
    assert scrub("if true") is None
    assert scrub("echo $(date") is None
    # zsh accepts a heredoc with no end, so one cannot mark its own.
    assert scrub("cat <<EOF\nit's here\nEOF") is None


def test_keeps_ordinary_long_names():
    for command in [
        "diktat model download whisper-large-v3-turbo-q5_0",
        "diktat transcribe recording-2026-11-05T15-37-55.opus",
        "cp Qwen3-ASR-1.7B-Q5_K_M.gguf .",
        "git checkout a1b2c3d",
    ]:
        assert scrub(command) == command, command


def test_rewrites_identity():
    assert scrub("cd /home/alice/code") == "cd ~/code"
    assert scrub("ls /Users/alice") == "ls ~"
    assert scrub("ssh alice@laptop") == "ssh user@host"
    assert scrub("git config user.email alice@acme.com") == "git config user.email user@example.com"
    assert scrub("ping laptop.local") == "ping host.local"
    # The user name inside another word is still a name.
    assert scrub("vim alice_notes") == "vim user_notes"
    # But not as part of a longer word.
    assert scrub("vim malice.txt") == "vim malice.txt"


def test_ip_addresses_get_stable_fakes():
    s = Scrubber("alice", "laptop", [])
    assert s("ssh 34.12.0.9") == "ssh 192.0.2.1"
    assert s("ping 8.8.8.8") == "ping 192.0.2.2"
    assert s("scp f 34.12.0.9:") == "scp f 192.0.2.1:"
    assert s("curl 127.0.0.1:8080") == "curl 127.0.0.1:8080"


def test_drop_words_and_phrases():
    drop = ["bob", "acme", "knee surgery"]
    assert scrub("vim notes/bob_meeting", drop) is None
    assert scrub("cd work/ACME-site", drop) is None
    assert scrub("git commit -m 'Notes on knee surgery.'", drop) is None
    assert scrub("vim notes/bobcat", drop) == "vim notes/bobcat"
    assert scrub("vim surgery_notes", drop) == "vim surgery_notes"


def test_review_removes_named_lines_and_names_across_chunks(monkeypatch):
    monkeypatch.setattr(clean_history, "CHUNK", 2)
    raw = b"cd work/acme\nls\nvim knee_notes\ngit status\ncat acme-report.txt\n"
    asked = []

    def ask(numbered):
        asked.append(numbered)
        if "acme\n" in numbered + "\n" and numbered.startswith("0\t"):
            return 'Here: {"lines": [0], "words": ["acme"]}'
        if numbered.startswith("2\t"):
            return '```json\n{"lines": [2], "words": []}\n```'
        return '{"lines": [], "words": []}'

    assert clean(raw, "alice", "laptop", ask) == ["ls", "git status"]
    assert sorted(asked)[0] == "0\tcd work/acme\n1\tls"


def test_review_rejects_line_numbers_from_another_chunk():
    ask = lambda numbered: json.dumps({"lines": [7], "words": []})
    try:
        clean(b"ls\n", "alice", "laptop", ask)
    except ValueError as e:
        assert "outside its chunk" in str(e)
    else:
        raise AssertionError("expected ValueError")
