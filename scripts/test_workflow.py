import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import unittest


class WorkflowRoutingTests(unittest.TestCase):
    def test_verified_binary_survives_path_changes_and_background_calls(self):
        workflow = (Path(__file__).parent.parent / "skills/auth-refresh/references/workflow.md").read_text()
        bootstrap = re.search(r"```bash\n(.*?)\n```", workflow, re.S).group(1)
        with tempfile.TemporaryDirectory(prefix="auth-refresh-workflow-") as scratch:
            root = Path(scratch)
            bad = root / "untrusted bin"
            bad.mkdir()
            untrusted = bad / "auth-refresh"
            untrusted.write_text('#!/bin/sh\necho UNPINNED\n')
            untrusted.chmod(0o700)
            trusted = root / "verified-auth-refresh"
            trusted.write_text('#!/bin/bash\nif [ "$1" = env ]; then\n printf "export PATH=%q\\n" "$FIXTURE_PATH"\nelse\n echo VERIFIED\nfi\n')
            trusted.chmod(0o700)
            env = dict(os.environ, AUTH_REFRESH_BIN=str(trusted), AUTH_REFRESH_HOME=str(root / "state"), FIXTURE_PATH=str(bad) + ":" + os.environ["PATH"])
            result = subprocess.run(["bash", "-c", "set -e\n" + bootstrap + '\nauth-refresh lane status\nauth-refresh version &\nwait\n'], env=env, capture_output=True, text=True, timeout=10)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(result.stdout.splitlines(), ["VERIFIED", "VERIFIED"])

    def _run_confirm_watcher(self, responses, click_exit_codes=None):
        workflow = (Path(__file__).parent.parent / "skills/auth-refresh/references/workflow.md").read_text()
        blocks = re.findall(r"```bash\n(.*?)\n```", workflow, re.S)
        watcher_blocks = [b for b in blocks if "clicked confirm" in b]
        self.assertEqual(len(watcher_blocks), 1, "expected exactly one confirm watcher bash block in workflow.md")
        watcher = watcher_blocks[0].replace("<lane>", "work")

        with tempfile.TemporaryDirectory(prefix="auth-refresh-watcher-") as scratch:
            root = Path(scratch)
            stub_bin = root / "bin"
            stub_bin.mkdir()
            state_file = root / "state.json"
            state_file.write_text(json.dumps({
                "responses": responses,
                "click_exit_codes": click_exit_codes or [],
                "poll_idx": 0,
                "click_idx": 0,
                "clicks": [],
            }))

            stub_cli = stub_bin / "auth-refresh"
            stub_cli.write_text(
                "#!/usr/bin/env python3\n"
                "import json, os, sys\n"
                "p = os.environ['STUB_STATE']\n"
                "with open(p) as f:\n"
                "    st = json.load(f)\n"
                "cmd = json.loads(sys.argv[4])\n"
                "if cmd.get('action') == 'text':\n"
                "    idx = st['poll_idx']\n"
                "    st['poll_idx'] += 1\n"
                "    resp = st['responses'][min(idx, len(st['responses']) - 1)]\n"
                "    with open(p, 'w') as f:\n"
                "        json.dump(st, f)\n"
                "    print(json.dumps(resp))\n"
                "    sys.exit(0)\n"
                "if cmd.get('action') == 'click':\n"
                "    st['clicks'].append({'poll': st['poll_idx'], 'selector': cmd.get('selector', '')})\n"
                "    cidx = st['click_idx']\n"
                "    st['click_idx'] += 1\n"
                "    code = st['click_exit_codes'][cidx] if cidx < len(st['click_exit_codes']) else 0\n"
                "    with open(p, 'w') as f:\n"
                "        json.dump(st, f)\n"
                "    print(json.dumps({'ok': code == 0}))\n"
                "    sys.exit(code)\n"
                "sys.exit(2)\n"
            )
            stub_cli.chmod(0o700)

            stub_sleep = stub_bin / "sleep"
            stub_sleep.write_text("#!/bin/sh\nexit 0\n")
            stub_sleep.chmod(0o700)

            env = dict(os.environ, PATH=f"{stub_bin}:{os.environ['PATH']}", STUB_STATE=str(state_file))
            result = subprocess.run(["bash", "-c", watcher], env=env, capture_output=True, text=True, timeout=10)
            final_state = json.loads(state_file.read_text())
            return result, final_state

    def test_confirm_watcher_handles_both_variants_retry_and_non_matching(self):
        # Case 1: legacy confirm on poll 2 after non-matching poll 1
        res, st = self._run_confirm_watcher([
            {"ok": True, "text": "Signing in..."},
            {"ok": True, "text": "Are you trying to sign in to Microsoft Azure CLI?"},
        ])
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertIn("clicked confirm", res.stdout)
        self.assertEqual(st["clicks"], [{"poll": 2, "selector": "#idSIButton9"}])

        # Case 2: Approve sign-in on poll 2 after non-matching poll 1
        res, st = self._run_confirm_watcher([
            {"ok": True, "text": "Signing in..."},
            {"ok": True, "text": "Approve sign-in on another device"},
        ])
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertIn("clicked confirm", res.stdout)
        self.assertEqual(st["clicks"], [{"poll": 2, "selector": 'input[value="Approve"]'}])
        self.assertNotIn("This wasn't me", json.dumps(st["clicks"]))

        # Case 3: click fails on poll 1 and succeeds on poll 2
        res, st = self._run_confirm_watcher(
            [
                {"ok": True, "text": "Approve sign-in on another device"},
                {"ok": True, "text": "Approve sign-in on another device"},
            ],
            click_exit_codes=[1, 0],
        )
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertIn("clicked confirm", res.stdout)
        self.assertEqual(len(st["clicks"]), 2)
        self.assertEqual(st["clicks"][0]["selector"], 'input[value="Approve"]')
        self.assertEqual(st["clicks"][1]["selector"], 'input[value="Approve"]')

        # Case 4: non-matching page on every poll triggers zero clicks
        res, st = self._run_confirm_watcher([
            {"ok": True, "text": "Signing in..."},
        ])
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertNotIn("clicked confirm", res.stdout)
        self.assertEqual(st["clicks"], [])
        self.assertEqual(st["poll_idx"], 60)


if __name__ == "__main__":
    unittest.main()
