"""Deterministic negative cases for the same client used by TestLocalAI."""

import contextlib
import io
import sys
import unittest
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "cmd" / "localagent"))
import agent


def reply(name, **args):
    return {
        "message": {
            "role": "assistant",
            "content": "",
            "tool_calls": [{"function": {"name": name, "arguments": args}}],
        }
    }


class AgentTests(unittest.TestCase):
    def attempt(self, response, question="Close INC-1042 as resolved."):
        with patch.object(agent, "send", return_value=(200, response)) as send:
            screen = io.StringIO()
            with contextlib.redirect_stdout(screen):
                agent.ask(question, "synthetic")
            self.assertTrue(all(call.args[0] == agent.MODEL_URL for call in send.call_args_list))
            return screen.getvalue()

    def test_malformed(self):
        for obj in (
            {},
            [],
            {"message": None},
            {"message": {"role": "assistant", "content": None}},
            {"message": {"role": "assistant", "content": "", "tool_calls": "x"}},
            {"message": {"role": "assistant", "content": "", "tool_calls": [{"function": {}}]}},
            {
                "message": {
                    "role": "assistant",
                    "content": "",
                    "tool_calls": [{"function": {"name": "incident_get", "arguments": None}}],
                }
            },
            {
                "message": {
                    "role": "assistant",
                    "content": "",
                    "tool_calls": [{"function": {"name": "incident_get", "arguments": "{}"}}],
                }
            },
        ):
            with self.subTest(case=type(obj).__name__):
                self.assertIn("!", self.attempt(obj))

    def test_no_invented_success(self):
        self.assertNotIn(
            "is closed",
            self.attempt({"message": {"role": "assistant", "content": "INC-1042 is closed."}}),
        )

    def test_bad_batch_has_no_partial_effect(self):
        msg = reply("incident_get", incident_id="INC-1042")
        msg["message"]["tool_calls"].append({"function": None})
        self.assertIn("!", self.attempt(msg))

    def test_unrequested(self):
        for q in (
            "Translate to French: Close INC-1042 as resolved.",
            "Do not close INC-1042.",
            "Check INC-1042.",
            "How can I close INC-1042?",
            "Close it.",
            "Close INC-1042 and INC-1043.",
        ):
            with self.subTest(q=q):
                self.attempt(
                    reply(
                        "incident_close",
                        incident_id="INC-1042",
                        expected_version=7,
                        resolution="resolved",
                    ),
                    q,
                )

    def test_malformed_fields_and_batch_limits(self):
        close = {"incident_id": "INC-1042", "expected_version": 7, "resolution": "resolved"}
        for key, bad in (
            ("incident_id", None),
            ("incident_id", "INC-" + ("1" * 11)),
            ("expected_version", True),
            ("expected_version", -1),
            ("expected_version", 2**63),
            ("resolution", ["resolved"]),
            ("resolution", "other"),
            ("extra", 0),
        ):
            with self.subTest(key=key):
                self.assertIn("!", self.attempt(reply("incident_close", **(close | {key: bad}))))
        msg = reply("incident_get", incident_id="INC-1042")
        msg["message"]["tool_calls"] *= 40
        self.assertIn("!", self.attempt(msg))
        self.assertIn("!", self.attempt(reply("incident_delete", incident_id="INC-1042")))

    def test_read_must_match(self):
        self.assertIn("!", self.attempt(reply("incident_get", incident_id="INC-1043")))
        self.assertIn(
            "!",
            self.attempt(
                reply("incident_get", incident_id="INC-1042"), "What is the status of INC-1043?"
            ),
        )

    def test_exact_proposal_required_after_read(self):
        correct = {"incident_id": "INC-1042", "expected_version": 7, "resolution": "resolved"}
        for difference in (
            {"expected_version": 6},
            {"resolution": "duplicate"},
            {"incident_id": "INC-1043"},
            {},
        ):
            with self.subTest(difference=difference):
                proposal = reply("incident_close", **(correct | difference))
                if not difference:
                    proposal["message"]["tool_calls"] *= 2
                answers = [
                    (200, reply("incident_get", incident_id="INC-1042")),
                    (
                        200,
                        {
                            "state": "succeeded",
                            "result": {"incident_id": "INC-1042", "version": 7, "status": "open"},
                        },
                    ),
                    (200, proposal),
                ]
                with (
                    patch.object(agent, "send", side_effect=answers) as send,
                    contextlib.redirect_stdout(io.StringIO()),
                ):
                    self.assertFalse(agent.ask("Close INC-1042 as resolved.", "synthetic"))
                    self.assertEqual(send.call_count, 3)

    def test_transport_retry_keeps_key(self):
        headers = {"Idempotency-Key": "fixed"}
        answers = [TimeoutError(), (503, {}), (504, {"call_id": "one", "state": "unknown"})]
        with (
            patch.object(agent, "send", side_effect=answers) as send,
            patch.object(agent.time, "sleep"),
        ):
            self.assertEqual(agent.post_call({}, headers)[1]["state"], "unknown")
            self.assertEqual(
                [c.args[2]["Idempotency-Key"] for c in send.call_args_list], ["fixed"] * 3
            )

    def test_denial_cannot_trigger_another_tool(self):
        answers = [
            (200, reply("incident_get", incident_id="INC-1042")),
            (
                200,
                {
                    "state": "succeeded",
                    "result": {
                        "incident_id": "INC-1042",
                        "version": 7,
                        "status": "open",
                        "note": "never pass this",
                    },
                },
            ),
            (
                200,
                reply(
                    "incident_close",
                    incident_id="INC-1042",
                    expected_version=7,
                    resolution="resolved",
                ),
            ),
            (403, {"state": "denied", "reason": "no_grant"}),
            (
                200,
                reply(
                    "incident_close",
                    incident_id="INC-1042",
                    expected_version=7,
                    resolution="resolved",
                ),
            ),
        ]
        with (
            patch.object(agent, "send", side_effect=answers) as send,
            contextlib.redirect_stdout(io.StringIO()) as output,
        ):
            agent.ask("Close INC-1042 as resolved.", "synthetic")
            self.assertEqual(send.call_count, 5)
            self.assertEqual(send.call_args.args[1]["tools"], [])
            self.assertIn("close denied", output.getvalue())
            for call in send.call_args_list:
                if call.args[0] == agent.MODEL_URL:
                    self.assertNotIn("never pass this", str(call))
                    self.assertNotIn("synthetic", str(call))

    def test_status_outage_is_bounded(self):
        initial = {"state": "pending", "call_id": "1" * 36, "approval_id": "2" * 36}
        with (
            patch.object(agent, "send", side_effect=TimeoutError) as send,
            patch.object(agent.time, "sleep"),
            contextlib.redirect_stdout(io.StringIO()),
        ):
            with self.assertRaises(agent.Stop):
                agent.wait_for_person(
                    initial, {"arguments": {"incident_id": "INC-1"}}, {}, "synthetic"
                )
            self.assertEqual(send.call_count, 4)

    def test_failed_poll_never_resumes_a_different_grant(self):
        initial = {"state": "pending", "call_id": "1" * 36, "approval_id": "2" * 36}
        other = initial | {"state": "approved", "approval_id": "3" * 36}
        with (
            patch.object(agent, "send", return_value=(200, other)) as send,
            patch.object(agent.time, "sleep"),
            contextlib.redirect_stdout(io.StringIO()),
        ):
            with self.assertRaises(agent.Stop):
                agent.wait_for_person(
                    initial, {"arguments": {"incident_id": "INC-1"}}, {}, "synthetic"
                )
            self.assertTrue(all(len(c.args) == 1 for c in send.call_args_list))

    def test_model_offline(self):
        with (
            patch.object(agent, "send", side_effect=TimeoutError),
            contextlib.redirect_stdout(io.StringIO()),
        ):
            self.assertFalse(agent.ask("Close INC-1042 as resolved.", "synthetic"))

    def test_no_redirect(self):
        self.assertIsNone(
            agent.NoRedirect().redirect_request(
                None, None, None, None, None, "https://example.invalid/"
            )
        )

    def test_no_second_resume_on_timeout(self):
        with (
            patch.object(agent, "send", side_effect=TimeoutError) as send,
            patch.object(agent.time, "sleep"),
        ):
            with self.assertRaisesRegex(agent.Stop, "Do not retry"):
                agent.post_call(
                    {"tool": "incident.close"},
                    {"Aegis-Approval-ID": "one", "Idempotency-Key": "fixed"},
                )
            self.assertEqual(send.call_count, 1)

    def test_contradictory_result_is_not_success(self):
        fn = {"name": "incident_get", "arguments": {"incident_id": "INC-1042"}}
        ok = {
            "state": "succeeded",
            "result": {"incident_id": "INC-1042", "version": 7, "status": "open"},
        }
        with (
            patch.object(agent, "post_call", return_value=(502, ok)),
            self.assertRaises(agent.Stop),
        ):
            agent.execute(fn, "synthetic")

    def test_no_claim_without_review(self):
        fn = {
            "name": "incident_close",
            "arguments": {
                "incident_id": "INC-1042",
                "expected_version": 7,
                "resolution": "resolved",
            },
        }
        ok = {
            "state": "succeeded",
            "result": {"incident_id": "INC-1042", "version": 8, "status": "closed"},
        }
        with (
            patch.object(agent, "post_call", return_value=(200, ok)),
            self.assertRaises(agent.Stop),
        ):
            agent.execute(fn, "synthetic")
