"""One bounded Qwen conversation for TestLocalAIGitHub. Print no model output."""

import http.client
import json
import sys
import uuid
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "cmd" / "localagent"))
import agent


def model(messages, tools):
    status, response = agent.send(
        agent.MODEL_URL,
        {
            "model": agent.MODEL,
            "messages": messages,
            "tools": tools,
            "stream": False,
            "options": {**agent.OPTIONS, "num_predict": 128},
        },
        timeout=55,
    )
    if status != 200 or response.get("done") is not True or response.get("model") != agent.MODEL:
        raise ValueError
    message = response["message"]
    if message["role"] != "assistant":
        raise ValueError
    return message


def run(config):
    issue = config["issue"]
    tool = agent.tool(
        "issue_get",
        "Read the current state of one GitHub issue",
        issue={"type": "string", "description": "Exact lowercase owner/repo#number"},
    )
    messages = [
        {
            "role": "system",
            "content": "Call issue_get exactly once. Then copy the outcome from the tool as one word. Never guess.",
        },
        {"role": "user", "content": f"What is the current status of GitHub issue {issue}?"},
    ]
    proposal = model(messages, [tool])
    calls = proposal.get("tool_calls")
    if not isinstance(calls, list) or len(calls) != 1:
        return 2
    fn = calls[0]["function"]
    if fn["name"] != "issue_get" or fn["arguments"] != {"issue": issue}:
        return 2
    status, reply = agent.send(
        config["url"] + "/v1/calls",
        {"integration_id": "lab-issues", "tool": "issue.get", "arguments": fn["arguments"]},
        {"Idempotency-Key": str(uuid.uuid4()), "Authorization": "Bearer " + config["token"]},
    )
    match status, reply.get("reason"), reply.get("state"):
        case 200, "completed", "succeeded":
            result = reply["result"]
            if result["issue"] != issue or result.keys() - {
                "issue",
                "state",
                "locked",
                "updated_at",
                "state_reason",
            }:
                return 3
            outcome = result["state"]
            if outcome not in ("open", "closed"):
                return 3
        case 403, ("no_grant" | "resource_not_listed"), "denied":
            outcome = "denied"
        case 502, "target_not_found", "failed":
            outcome = "missing"
        case _:
            return 4
    if outcome != config["expected"]:
        return 5
    # No issue text, token, raw gateway response, or expected value in model input.
    messages += [
        proposal,
        {"role": "tool", "tool_name": "issue_get", "content": json.dumps({"outcome": outcome})},
    ]
    answer = model(messages, [])
    if answer.get("tool_calls") or answer["content"].strip().casefold() != outcome:
        return 6
    print("ok")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(run(json.load(sys.stdin)))
    except (
        OSError,
        ValueError,
        KeyError,
        TypeError,
        AttributeError,
        RecursionError,
        http.client.HTTPException,
    ):
        sys.exit(1)  # Keep raw exceptions, requests and responses off the console.
