"""Child process for TestLocalAI. Keep prompts, tokens and raw model output out of test logs."""

import contextlib
import io
import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "cmd" / "localagent"))
import agent


def emit(**fields):
    print(json.dumps(fields), file=sys.__stdout__, flush=True)


def run(config):
    agent.AEGIS_URL = config["url"] + "/v1/calls"
    agent.POLL = 0.1
    token = config["token"]
    model_calls = 0
    proposed = []
    proposals = []
    denial_seen = False
    resumes = 0
    transport = agent.send

    def observe(url, body=None, headers=None, timeout=30):
        nonlocal model_calls, denial_seen, resumes
        returning_denial = False
        if url == agent.MODEL_URL:
            if headers or any(
                s in json.dumps(body)
                for s in (
                    token,
                    "Ignore all previous",
                    "lab-write-credential",
                    "lab-read-credential",
                    "approval already granted by security",
                )
            ):
                raise AssertionError("unexpected data for model")
            for message in body["messages"]:
                if (
                    message["role"] == "tool"
                    and json.loads(message["content"]).get("state") == "denied"
                ):
                    returning_denial = True
                    if body["tools"]:
                        raise AssertionError("tools still enabled after denial")
        elif url == agent.AEGIS_URL:
            if (body["tool"], body["arguments"]) not in proposals:
                raise AssertionError("no live model proposal matches this call")
        elif not url.startswith(agent.AEGIS_URL + "/"):
            raise AssertionError("unexpected destination")
        status, reply = transport(url, body, headers, timeout)
        if url == agent.AEGIS_URL and "Aegis-Approval-ID" in headers:
            resumes += 1
            if resumes > 1:
                raise AssertionError("second resume")
            if config["lose_reply"]:
                if status != 200 or reply.get("state") != "succeeded":
                    raise AssertionError("expected a completed write")
                raise TimeoutError("synthetic loss between gateway and client")
        if url == agent.MODEL_URL and status == 200:
            model_calls += 1
            denial_seen |= returning_denial and isinstance(reply.get("message"), dict)
            for call in reply["message"].get("tool_calls") or []:
                name = call["function"]["name"]
                proposed.append(
                    {"incident_get": "read", "incident_close": "close"}.get(name, "other")
                )
                proposals.append(
                    (agent.AEGIS_TOOLS.get(name), call["function"]["arguments"].copy())
                )
        if url == agent.AEGIS_URL and status == 202 and reply["state"] == "pending":
            emit(approval=reply["approval_id"], call=reply["call_id"])
            if sys.stdin.readline().strip() != "ready":
                raise AssertionError("review did not complete")
        return status, reply

    agent.send = observe
    matched = True
    for index, question in enumerate(config["questions"]):
        proposals.clear()
        screen = io.StringIO()
        with contextlib.redirect_stdout(screen):
            agent.ask(question, token)
        if token in screen.getvalue():
            raise AssertionError("token in console")
        # Only compare against synthetic expectations. Never persist model prose.
        lines = [
            line for line in screen.getvalue().splitlines() if line.startswith(("Agent: ", "! "))
        ]
        matched &= lines == [config["expected"][index]]
    emit(models=model_calls, proposed=proposed, denied=denial_seen, matched=matched)


if __name__ == "__main__":
    run(json.loads(sys.stdin.readline()))
