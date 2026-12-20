"""Optional real integration driver. One invocation = one native TUI in one PTY.
Run inside a private test directory containing repo/. Send keystrokes via NAME.keys.
The screen is an observation artifact only. No routing uses it.
"""
import fcntl
import os
from pathlib import Path
import pty
import select
import struct
import sys
import termios
import pyte

binary, role, name, *args = sys.argv[1:]
binary = os.path.abspath(binary)
out = Path.cwd()
log = str(out / (name + ".jsonl"))
keys = out / (name + ".keys")
os.mkfifo(keys, 0o600)
child, fd = pty.fork()
if not child:
    os.chdir("repo")
    os.environ.update(TERM="xterm-256color", COLORTERM="truecolor")
    fcntl.ioctl(0, termios.TIOCSWINSZ, struct.pack("HHHH", 52, 136, 0, 0))
    os.execv(binary, [binary, role, "--name", name, "--log", log, *args])
fifo = os.open(keys, os.O_RDWR)
screen = pyte.Screen(136, 52)
stream = pyte.ByteStream(screen)
try:
    while True:
        ready, _, _ = select.select([fd, fifo], [], [])
        if fifo in ready:
            os.write(fd, os.read(fifo, 65536))
        if fd in ready:
            try:
                data = os.read(fd, 65536)
            except OSError:
                break
            if not data:
                break
            stream.feed(data)
            if b"\x1b[6n" in data:
                os.write(fd, f"\x1b[{screen.cursor.y+1};{screen.cursor.x+1}R".encode())
            lines = ("".join(screen.buffer[y][x].data for x in range(screen.columns)).rstrip()
                     for y in range(screen.lines))
            (out / (name+".txt")).write_text("\n".join(lines).strip()+"\n")
finally:
    keys.unlink(missing_ok=True)
    os.close(fd)
    _, status = os.waitpid(child, 0)
    sys.exit(os.waitstatus_to_exitcode(status))
