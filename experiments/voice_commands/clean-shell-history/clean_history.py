#!/usr/bin/env python3
"""Turn a zsh or bash history file into an anonymized list of commands.

    clean_history.py HISTFILE OUT

Patterns drop every command that looks like it holds a secret, and rewrite
home directories, the user and host names, email addresses and IP addresses.
What no pattern can find, names of people, clients and private projects, is
judged by Claude: the commands go in chunks to `claude -p` subprocesses that
save no session, each answers with the lines to remove and the names that
make them sensitive, and those names are then removed wherever else they
appear. The judgements are held in memory and written nowhere; OUT is the
only file this produces.

OUT is the commands as typed, one after another, as a shell would have read
them: a script nobody runs. A command spanning several lines needs no
marking, because its syntax says where it ends, and `segment` reads the file
back by that rule. A command that would not read back as itself, such as one
with an unclosed quote, is dropped.
"""

import argparse
import concurrent.futures
import getpass
import ipaddress
import json
import re
import shlex
import socket
import subprocess
import sys
import tempfile

ZSH_META = 0x83
ZSH_EXTENDED = re.compile(r"^: \d+:\d+;")
BASH_TIMESTAMP = re.compile(r"^#\d+$")

MAX_LENGTH = 400

SECRET_PATTERNS = [
    re.compile(p)
    for p in [
        r"(?i)(api[_-]?key|token|secret|passw(or)?d|passwd|credential)s?[\"']?\s*[=:]",
        r"(?i)\b[A-Z0-9_]*(KEY|TOKEN|SECRET|PASSWORD|PASS|AUTH)[A-Z0-9_]*=",
        r"(?i)\bauthorization:|\bbearer\s",
        r"-----BEGIN",
        r"://[^/\s:@]+:[^/\s@]+@",
        r"\b(ghp|gho|ghs|github_pat|glpat|xox[abp]|sk|AKIA|AIza)[_-]?[A-Za-z0-9_-]{12,}",
        # Keys and session ids: a long unbroken run mixing case and digits,
        # where names people make up have separators.
        r"(?<![A-Za-z0-9])(?=[A-Za-z0-9]*[A-Z])(?=[A-Za-z0-9]*[a-z])"
        r"(?=[A-Za-z0-9]*\d)[A-Za-z0-9]{20,}(?![A-Za-z0-9])",
        r"(?<![0-9a-fA-F])[0-9a-fA-F]{32,}(?![0-9a-fA-F])",
    ]
]

HOME = re.compile(r"/(home|Users)/[^/\s'\"]+")
EMAIL = re.compile(r"[\w.+-]+@[\w-]+(\.[\w-]+)+")
IPV4 = re.compile(r"(?<![\d.])(\d{1,3}\.){3}\d{1,3}(?![\d.])")

CHUNK = 200
WORKERS = 6

REVIEW_PROMPT = """\
You review shell commands from a developer's history before they are published \
in a dataset of commands people typically type. Each command opens with its \
number and a tab, and may run over several lines. Find what must not be \
published:

- names of people, including inside file names
- employers, clients and their projects, private repositories and branches
- hostnames, cloud project ids, bucket names, account numbers, serial numbers
- places that locate the user
- secrets, and medical, legal, financial or intimate matters
- media that looks pirated, and anything the user would not want read aloud
- fragments that are not a whole command

Public tools, packages, public repositories and ordinary words are fine. So are \
the user's own scripts and aliases, which the dataset wants. When unsure about \
a line, remove it.

Reply with JSON and nothing else:
{"lines": [numbers of the lines to remove], "words": [sensitive names]}

"words" are searched for across the whole history, and every command holding \
one is removed. List a name exactly as written, and only if it is sensitive \
wherever it appears: a client's name belongs there, a word like "journal" or \
"notes" does not."""


def unmetafy(raw: bytes) -> bytes:
    """Undo zsh's encoding of bytes >= 0x83 as 0x83 followed by byte ^ 0x20."""
    out = bytearray()
    it = iter(raw)
    for b in it:
        out.append(next(it) ^ 0x20 if b == ZSH_META else b)
    return bytes(out)


def parse(raw: bytes) -> list[str]:
    """Commands in order, multi-line ones joined back up, timestamps dropped."""
    lines = unmetafy(raw).decode("utf-8", errors="replace").split("\n")
    zsh = any(ZSH_EXTENDED.match(line) for line in lines[:50])
    commands: list[str] = []
    for line in lines:
        if zsh and not ZSH_EXTENDED.match(line):
            # Every entry opens with a timestamp, so this continues the last
            # one. zsh usually writes the newline as backslash-newline.
            if commands:
                commands[-1] = commands[-1].removesuffix("\\") + "\n" + line
        elif not BASH_TIMESTAMP.match(line):
            commands.append(ZSH_EXTENDED.sub("", line))
    return [c.rstrip() for c in commands if c.strip()]


# Syntax that can leave a command open across lines without an open quote.
BLOCK = re.compile(r"\b(for|while|until|if|case|select|repeat|function)\b|[({`]|<<")


def complete(text: str) -> bool:
    """Whether a shell would run this, not wait for another line."""
    if text.rstrip().endswith(("|", "&&", "||")):
        return False
    if BLOCK.search(text):
        # zsh parses without running: -f reads no startup files, -n executes nothing.
        return subprocess.run(
            ["zsh", "-f", "-n", "-c", text], capture_output=True
        ).returncode == 0
    try:
        shlex.split(text)
    except ValueError:  # an open quote or a trailing backslash
        return False
    return True


def segment(text: str) -> list[str]:
    """Split a file of commands, typed one after another, back into commands."""
    commands = []
    pending: list[str] = []
    for line in text.splitlines():
        pending.append(line)
        if complete("\n".join(pending)):
            commands.append("\n".join(pending))
            pending = []
    if pending:
        commands.append("\n".join(pending))
    return commands


class Scrubber:
    def __init__(self, user: str, host: str, drop: list[str]):
        self.names = [
            (re.compile(rf"(?<![^\W_]){re.escape(name)}(?![^\W_])"), fake)
            for name, fake in [(user, "user"), (host, "host")]
            if name
        ]
        self.drop = [
            re.compile(rf"(?<![^\W_]){re.escape(w)}(?![^\W_])", re.IGNORECASE)
            for w in drop
        ]
        self.ips: dict[str, str] = {}

    def fake_ip(self, match: re.Match) -> str:
        ip = match.group(0)
        try:
            addr = ipaddress.IPv4Address(ip)
        except ipaddress.AddressValueError:
            return ip
        if addr.is_loopback or addr.is_unspecified:
            return ip
        if ip not in self.ips:
            # 192.0.2.0/24 is reserved for documentation.
            self.ips[ip] = f"192.0.2.{len(self.ips) % 254 + 1}"
        return self.ips[ip]

    def __call__(self, command: str) -> str | None:
        # Followed by another command, it must still read back as itself.
        if len(command) > MAX_LENGTH or segment(command + "\nls") != [command, "ls"]:
            return None
        if any(p.search(command) for p in SECRET_PATTERNS):
            return None
        if any(p.search(command) for p in self.drop):
            return None
        command = HOME.sub("~", command)
        command = EMAIL.sub("user@example.com", command)
        command = IPV4.sub(self.fake_ip, command)
        for pattern, fake in self.names:
            command = pattern.sub(fake, command)
        return command


def claude(model: str, system: str, prompt: str, *options: str) -> str:
    """One answer, from a subprocess that reads no settings and saves no session."""
    with tempfile.TemporaryDirectory() as cwd:
        return subprocess.run(
            ["claude", "-p", "--model", model, "--tools", "", "--strict-mcp-config",
             "--no-session-persistence", "--setting-sources", "",
             "--system-prompt", system, *options],
            input=prompt, capture_output=True, text=True, check=True, cwd=cwd,
        ).stdout.strip()


def review(commands: list[str], ask) -> tuple[set[int], set[str]]:
    """Indexes of the commands to remove, and the names to remove everywhere."""

    def one(start: int) -> tuple[set[int], set[str]]:
        chunk = commands[start : start + CHUNK]
        numbered = "\n".join(
            f"{start + i}\t{c}" for i, c in enumerate(chunk)
        )
        reply = ask(numbered)
        verdict = json.loads(reply[reply.index("{") : reply.rindex("}") + 1])
        lines = {int(n) for n in verdict["lines"]}
        stray = lines - set(range(start, start + len(chunk)))
        if stray:
            raise ValueError(f"review named lines outside its chunk: {sorted(stray)}")
        return lines, {w for w in verdict["words"] if w.strip()}

    lines: set[int] = set()
    words: set[str] = set()
    with concurrent.futures.ThreadPoolExecutor(WORKERS) as pool:
        for chunk_lines, chunk_words in pool.map(one, range(0, len(commands), CHUNK)):
            lines |= chunk_lines
            words |= chunk_words
    return lines, words


def clean(raw: bytes, user: str, host: str, ask) -> list[str]:
    scrub = Scrubber(user, host, [])
    commands = [c for c in map(scrub, parse(raw)) if c is not None]
    lines, words = review(commands, ask)
    named = Scrubber(user, host, sorted(words)).drop
    return [
        c
        for i, c in enumerate(commands)
        if i not in lines and not any(p.search(c) for p in named)
    ]


def main() -> None:
    parser = argparse.ArgumentParser(description="Anonymize a zsh or bash history file.")
    parser.add_argument("histfile")
    parser.add_argument("out")
    parser.add_argument("--model", default="claude-opus-5-5")
    parser.add_argument("--user", default=getpass.getuser())
    parser.add_argument("--host", default=socket.gethostname())
    args = parser.parse_args()

    with open(args.histfile, "rb") as f:
        raw = f.read()
    commands = clean(raw, args.user, args.host, lambda n: claude(args.model, REVIEW_PROMPT, n))
    with open(args.out, "w") as f:
        f.writelines(c + "\n" for c in commands)
    print(f"{len(parse(raw))} commands read, {len(commands)} kept", file=sys.stderr)


if __name__ == "__main__":
    main()
