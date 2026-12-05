"""CI-only patch for the signed Ubuntu x11vnc source package.

Keep every original XTEST operation and synchronize its own X connection
before returning. Fail closed if the expected upstream source changes.
This is not a production dependency or a substitute for real input tests.
"""
from pathlib import Path
import re
import sys

path = Path(sys.argv[1])
source = path.read_text(encoding="utf-8")
calls = (
    "XTestFakeKeyEvent(dpy, key, down, delay);",
    "XTestFakeButtonEvent(dpy, button, is_press, delay);",
    "XTestFakeMotionEvent(dpy, screen, x, y, delay);",
)
for call in calls:
    pattern = r"(?m)^([ \t]*)" + re.escape(call) + r"[ \t]*$"
    source, count = re.subn(
        pattern,
        lambda m: m.group(0) + "\n" + m.group(1) + "XSync(dpy, False);",
        source,
    )
    if count != 1:
        raise SystemExit(f"unexpected source: {call} matched {count} times")
path.write_text(source, encoding="utf-8")
print("BROWSER_X11VNC_SYNC_SOURCE_PATCHED")
