"""Tests for smctl's report of a failed start (W-0033 slice 1, criterion 8).

smctl runs against a stand-in `systemctl` first on PATH, a script that only reads and writes
files in a temporary directory: nothing here reaches the user's systemd or the real smd unit.

A start that smd refuses for its lock exits 4 (the station's folders are in use) or 5 (a lock
file that cannot be used), and the unit stops in `failed`. smctl reports those two by name, and
everything else as today's crash message. It trusts the exit status only for this start's own
process: systemd's ExecMainCode/ExecMainStatus "either contain information of the last run of
the process or of the current running process", and Result "encodes the execution result of
the last run of the service" (org.freedesktop.systemd1(5), systemd 259). So the status counts
only when ExecMainStartTimestampMonotonic moved during the start, Result is "exit-code" and
ExecMainCode is 1 (CLD_EXITED, not a signal).
"""

import os
import shutil
import stat
import subprocess
import tempfile
import textwrap
import unittest

_here = os.path.dirname(os.path.abspath(__file__))
SMCTL = os.path.join(_here, "smctl.sh")

# The stand-in: `is-active` prints the state file; `start`/`restart` write the state and the
# properties the case set for after the start; `show` prints the current properties, or fails
# when the case says they cannot be read.
FAKE = textwrap.dedent(
    """\
    #!/usr/bin/env bash
    d="$FAKE_SYSTEMD_DIR"
    args=" $* "
    case "$args" in
      *" is-active "*) cat "$d/state"; [ "$(cat "$d/state")" = active ] ;;
      *" start "*|*" restart "*) cp "$d/after-state" "$d/state"; cp "$d/after-props" "$d/props" ;;
      *" show "*)
        [ -e "$d/show-fails" ] && exit 1
        [ -e "$d/show-fails-once" ] && { rm -f "$d/show-fails-once"; exit 1; }
        if [[ "$args" == *" --value "* ]]; then
          for p in $*; do :; done
          grep "^ExecMainStartTimestampMonotonic=" "$d/props" | cut -d= -f2
        else
          cat "$d/props"
        fi ;;
      *) exit 0 ;;
    esac
    """
)


def props(mark, result, code, status):
    return (
        f"ExecMainStartTimestampMonotonic={mark}\nResult={result}\n"
        f"ExecMainCode={code}\nExecMainStatus={status}\n"
    )


class FailedStartReport(unittest.TestCase):
    def setUp(self):
        self.base = tempfile.mkdtemp(prefix="smctl-test-")
        self.bin = os.path.join(self.base, "bin")
        self.state = os.path.join(self.base, "systemd")
        os.mkdir(self.bin)
        os.mkdir(self.state)
        fake = os.path.join(self.bin, "systemctl")
        with open(fake, "w") as f:
            f.write(FAKE)
        os.chmod(fake, stat.S_IRWXU)

    def tearDown(self):
        shutil.rmtree(self.base, ignore_errors=True)  # exactly the directory this test made

    def write(self, name, body):
        with open(os.path.join(self.state, name), "w") as f:
            f.write(body)

    def run_smctl(self, verb, before, after, show_fails=False, show_fails_once=False):
        self.write("state", "inactive\n")
        self.write("props", before)
        self.write("after-state", "failed\n")
        self.write("after-props", after)
        if show_fails:
            self.write("show-fails", "")
        if show_fails_once:
            self.write("show-fails-once", "")
        env = {"PATH": self.bin + ":/usr/bin:/bin", "HOME": self.base, "FAKE_SYSTEMD_DIR": self.state}
        r = subprocess.run(["bash", SMCTL, verb], env=env, capture_output=True, text=True, timeout=60)
        return r.returncode, r.stdout + r.stderr

    def assertReports(self, out, *phrases):
        for p in phrases:
            self.assertIn(p, out)

    def test_in_use_is_named(self):
        for verb in ("start", "restart"):
            code, out = self.run_smctl(verb, props(100, "success", 1, 0), props(200, "exit-code", 1, 4))
            self.assertEqual(code, 1)
            self.assertReports(out, "station folder is in use", "journalctl --user -u smd")
            self.assertNotIn("crashed", out)

    def test_an_unusable_lock_file_is_named(self):
        code, out = self.run_smctl("start", props(100, "success", 1, 0), props(200, "exit-code", 1, 5))
        self.assertEqual(code, 1)
        self.assertReports(out, "lock file", "cannot be used", "journalctl --user -u smd")
        self.assertNotIn("crashed", out)
        self.assertNotIn("station folder is in use", out)

    def test_a_stale_status_from_an_earlier_run_keeps_the_generic_message(self):
        code, out = self.run_smctl("start", props(100, "exit-code", 1, 4), props(100, "exit-code", 1, 4))
        self.assertEqual(code, 1)
        self.assertReports(out, "crashed")
        self.assertNotIn("station folder is in use", out)

    def test_a_signal_with_the_same_number_keeps_the_generic_message(self):
        for result, code_ in (("signal", 2), ("core-dump", 3)):
            code, out = self.run_smctl("start", props(100, "success", 1, 0), props(200, result, code_, 4))
            self.assertEqual(code, 1)
            self.assertReports(out, "crashed")
            self.assertNotIn("station folder is in use", out)

    def test_an_unreadable_status_keeps_the_generic_message(self):
        code, out = self.run_smctl("start", props(100, "success", 1, 0), props(200, "exit-code", 1, 4), show_fails=True)
        self.assertEqual(code, 1)
        self.assertReports(out, "crashed")
        self.assertNotIn("station folder is in use", out)

    def test_an_unreadable_first_mark_keeps_the_generic_message(self):
        # The mark before the start cannot be read; the one after can, and shows an earlier
        # run's refusal. Nothing proves this start ran a process (codex review of 79e5fcac).
        code, out = self.run_smctl("start", props(100, "exit-code", 1, 4), props(100, "exit-code", 1, 4),
                                   show_fails_once=True)
        self.assertEqual(code, 1)
        self.assertReports(out, "crashed")
        self.assertNotIn("station folder is in use", out)

    def test_another_exit_code_keeps_the_generic_message(self):
        code, out = self.run_smctl("start", props(100, "success", 1, 0), props(200, "exit-code", 1, 1))
        self.assertEqual(code, 1)
        self.assertReports(out, "crashed")


if __name__ == "__main__":
    unittest.main()
