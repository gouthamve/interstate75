"""Print, and keep a short history on flash for when no computer is attached."""
import os
import time

PATH = "error.log"
MAX_BYTES = 4096


def log(*parts):
    line = " ".join(str(p) for p in parts)
    print(line)
    try:
        try:
            if os.stat(PATH)[6] > MAX_BYTES:
                os.remove(PATH)
        except OSError:
            pass
        with open(PATH, "a") as f:
            f.write("{} {}\n".format(time.ticks_ms() // 1000, line))
    except OSError:
        pass
