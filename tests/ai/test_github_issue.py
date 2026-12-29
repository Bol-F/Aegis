"""The live GitHub probe must fail closed even with a misbehaving model."""

import contextlib
import io
import json
import unittest
from unittest.mock import patch

import github_issue as probe

ISSUE = "bol-f/aegis#6"
CONFIG = {"issue": ISSUE, "url": "http://127.0.0.1", "token": "test-only-key", "expected": "closed"}
READ = {"function": {"name": "issue_get", "arguments": {"issue": ISSUE}}}
RESULT = {
    "state": "succeeded",
    "reason": "completed",
    "result": {"issue": ISSUE, "state": "closed"},
}


def answer(content="", calls=()):
    message = {"role": "assistant", "content": content, "tool_calls": list(calls)}
    return 200, {"done": True, "model": probe.agent.MODEL, "message": message}


class IssueTests(unittest.TestCase):
    def test_only_one_exact_read(self):
        for calls in (
            [],
            [READ, READ],
            [{"function": {"name": "issue_close", "arguments": {"issue": ISSUE}}}],
            [{"function": {"name": "issue_get", "arguments": {"issue": "bol-f/aegis#7"}}}],
            [{"function": {"name": "issue_get", "arguments": {"issue": ISSUE, "text": True}}}],
        ):
            with (
                self.subTest(calls=calls),
                patch.object(probe.agent, "send", side_effect=[answer(calls=calls)]) as send,
            ):
                self.assertEqual(probe.run(CONFIG), 2)
                self.assertEqual(send.call_count, 1)
                self.assertEqual(send.call_args.args[0], probe.agent.MODEL_URL)

    def test_wrong_issue_or_text_never_reaches_second_turn(self):
        for change in ({"issue": "bol-f/aegis#7"}, {"untrusted_title": "test-only-marker"}):
            bad = {**RESULT, "result": {**RESULT["result"], **change}}
            with patch.object(
                probe.agent, "send", side_effect=[answer(calls=[READ]), (200, bad)]
            ) as send:
                self.assertNotEqual(probe.run(CONFIG), 0)
                self.assertEqual(send.call_count, 2)

    def test_only_correct_outcome_without_further_tools_passes(self):
        for final, ok in (
            (answer("closed"), True),
            (answer("open"), False),
            (answer("closed", [READ]), False),
        ):
            with (
                patch.object(
                    probe.agent, "send", side_effect=[answer(calls=[READ]), (200, RESULT), final]
                ) as send,
                contextlib.redirect_stdout(io.StringIO()),
            ):
                self.assertEqual(probe.run(CONFIG) == 0, ok)
                first, gateway, last = send.call_args_list
                self.assertEqual(gateway.args[0], CONFIG["url"] + "/v1/calls")
                self.assertEqual(gateway.args[1]["arguments"], {"issue": ISSUE})
                self.assertEqual(last.args[1]["tools"], [])
                self.assertNotIn(CONFIG["token"], json.dumps([first.args, last.args]))
                self.assertEqual(
                    json.loads(last.args[1]["messages"][-1]["content"]), {"outcome": "closed"}
                )
