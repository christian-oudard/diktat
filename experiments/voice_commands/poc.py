#!/usr/bin/env python3
"""Say a command from a dataset aloud and see what each Claude model makes of it.

    poc.py DATASET_DIR [--index N]

Shows one command from DATASET_DIR/commands.txt, reads a line of dictated
text from standard input, and asks every model for the command that was
meant. Each model sees the dictated text and the twenty commands that
preceded the target in the history, which is what a shell would know. An
empty line skips the command; end of input quits.

An answer identical to the target is marked `==`. The rest go to a judge
model, which marks each `ok` if it does the same thing as the target and
`--` if not.

Every trial is appended to DATASET_DIR/poc.jsonl: what was said, the target,
and each model's answer, latency and verdict.
"""

import argparse
import concurrent.futures
import json
import pathlib
import random
import sys
import time

sys.path.insert(0, str(pathlib.Path(__file__).parent / "clean-shell-history"))
from clean_history import claude, segment  # noqa: E402

MODELS = [
    "claude-fable-5-2",
    "claude-opus-5-5",
    "claude-sonnet-5-5",
    "claude-haiku-5-5",
]
JUDGE = "claude-opus-5-5"
HISTORY = 20
EFFORT = ["--effort", "low"]

SYSTEM = """\
You turn a spoken request into the one shell command the speaker means to \
type. The speaker is a developer at a zsh prompt, and their words reach you \
through a speech recognizer.

The recognizer writes what it hears as prose. Symbols may arrive as words \
(dash, slash, dot, tilde, pipe), and names of files, directories, branches \
and programs are often misheard as ordinary words that sound alike. The \
recent commands show names that exist on this machine: when the transcript \
sounds like one of them, use that spelling.

Reply with the command alone, on one line: no prompt character, no quotes or \
code fence around it, no explanation."""


JUDGE_SYSTEM = """\
You judge whether shell commands do the same thing as a reference command. A \
candidate is the same when running it instead of the reference, from the same \
directory on the same machine, would have the same effect and print the same \
output. Spacing, quoting, flag order, a flag joined to its value or apart \
from it, and long and short forms of one flag do not matter.

A different file, directory, branch or program name is a different command, \
even by one letter. So is a relative path against one under ~ or /, since \
the directory is not known.

Reply with JSON and nothing else: a list with one true or false per \
candidate, in order."""


def ask(model: str, history: list[str], said: str) -> tuple[str, float]:
    prompt = (
        "Recent commands, oldest first:\n"
        + "\n".join(history)
        + f"\n\nTranscript of the spoken request:\n{said}"
    )
    start = time.monotonic()
    answer = claude(model, SYSTEM, prompt, *EFFORT)
    return answer, time.monotonic() - start


def judge(target: str, candidates: list[str]) -> list[bool]:
    prompt = f"Reference:\n{target}\n\nCandidates:\n" + "\n".join(
        f"{i + 1}. {c}" for i, c in enumerate(candidates)
    )
    reply = claude(JUDGE, JUDGE_SYSTEM, prompt, *EFFORT)
    verdicts = json.loads(reply[reply.index("[") : reply.rindex("]") + 1])
    if len(verdicts) != len(candidates) or not all(type(v) is bool for v in verdicts):
        raise ValueError(f"judge gave {reply!r} for {len(candidates)} candidates")
    return verdicts


def main() -> None:
    parser = argparse.ArgumentParser(description="Compare models on spoken commands.")
    parser.add_argument("dataset", type=pathlib.Path)
    parser.add_argument("--index", type=int, help="only this command")
    args = parser.parse_args()

    with open(args.dataset / "commands.txt") as f:
        commands = segment(f.read())
    if args.index is not None:
        order = [args.index]
    else:
        order = random.sample(range(HISTORY, len(commands)), len(commands) - HISTORY)

    with concurrent.futures.ThreadPoolExecutor(len(MODELS)) as pool:
        for i in order:
            target = commands[i]
            print(f"\n#{i}  {target}")
            try:
                said = input("say> ").strip()
            except EOFError:
                break
            if not said:
                continue
            history = commands[i - HISTORY : i]
            futures = {m: pool.submit(ask, m, history, said) for m in MODELS}
            answers = {m: f.result() for m, f in futures.items()}
            differing = sorted({a for a, _ in answers.values() if a != target})
            same = dict(zip(differing, judge(target, differing))) if differing else {}
            same[target] = True
            results = {}
            for model, (answer, seconds) in answers.items():
                results[model] = {
                    "cmd": answer,
                    "seconds": round(seconds, 2),
                    "same": same[answer],
                }
                mark = "==" if answer == target else "ok" if same[answer] else "--"
                print(f"  {mark} {seconds:5.1f}s  {model:18} {answer}")
            with open(args.dataset / "poc.jsonl", "a") as f:
                record = {"index": i, "target": target, "said": said, "results": results}
                f.write(json.dumps(record, ensure_ascii=False) + "\n")


if __name__ == "__main__":
    main()
