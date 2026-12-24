#!/usr/bin/env python3
"""A command at a terminal, with somebody there who answers.

    terminal.py ANSWER... -- COMMAND...

Every question, which ends with [y/N], gets the next answer: a line, or eof and interrupt for Ctrl+D and
Ctrl+C. What the terminal shows goes to the stdout. The status is the command's, or 98 when it asked for more
or fewer answers than there are.
"""

import os
import pty
import sys

QUESTION = b"[y/N] "
KEYS = {"eof": b"\x04", "interrupt": b"\x03"}


def talk(terminal, answers):
    """How many questions there were, once the command has let go of the terminal."""
    shown, asked = b"", 0
    while True:
        try:
            data = os.read(terminal, 4096)
        except OSError:
            # Linux ends the reading of a terminal nobody has open any more so.
            return asked
        if not data:
            return asked
        sys.stdout.buffer.write(data.replace(b"\r", b""))
        sys.stdout.buffer.flush()
        shown += data
        while shown.count(QUESTION) > asked:
            if asked == len(answers):
                return asked + 1
            answer = answers[asked]
            os.write(terminal, KEYS.get(answer, answer.encode() + b"\n"))
            asked += 1


def main():
    split = sys.argv.index("--")
    answers, command = sys.argv[1:split], sys.argv[split + 1 :]
    pid, terminal = pty.fork()
    if pid == 0:
        os.execv(command[0], command)
    asked = talk(terminal, answers)
    # A command that waits for one more answer ends with its terminal.
    os.close(terminal)
    status = os.waitstatus_to_exitcode(os.waitpid(pid, 0)[1])
    if asked != len(answers):
        print(f"terminal.py: {asked} questions, {len(answers)} answers", file=sys.stderr)
        sys.exit(98)
    sys.exit(status if status >= 0 else 128 - status)


if __name__ == "__main__":
    main()
