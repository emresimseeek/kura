# Agents

An agent is a user of kind `agent`. It has a name, can be assigned and mentioned
like anyone else, and appears in history as itself. It has no password, cannot
sign in to the web app and works only through its API keys. The person who owns
it manages those keys.

## Create an agent and a key

1. Under Settings, Workspace, Agents, add an agent.
2. Create an API key for it, choosing scopes and, ideally, projects.
3. Copy the key. It is shown once.

| Scope | Allows |
|---|---|
| `read` | Reading; every key has it |
| `write` | Creating and changing |
| `delete` | Deleting; off unless you choose it |

A key limited to projects works only on those. Keys can expire and can be
revoked at any time. Do not give an agent the `delete` scope unless it truly
needs it. Never commit a key to a repository.

## MCP

The MCP server is served over streamable HTTP at `/mcp` and takes the key as a
bearer token:

```json
{
  "mcpServers": {
    "kura": {
      "type": "http",
      "url": "https://kura.example.com/mcp",
      "headers": { "Authorization": "Bearer kura_REPLACE_ME" }
    }
  }
}
```

The exact configuration file and field names differ between clients. The tools
cover issues (`list_tasks`, `create_task`, `move_task` and others), pages,
sprints and epics. They follow the same permissions as the web app.

## Webhooks

When an issue is assigned to an agent, Kura can notify a URL. An administrator
adds it under Administration, Webhooks, choosing the workspace and optionally
the project and agent. The signing secret is shown once.

The request is a `POST` with this body. It never contains the title or
description; the agent reads those over MCP.

```json
{
  "event_id": "...",
  "kind": "agent.assigned",
  "project_key": "NOVA",
  "issue_key": "NOVA-12",
  "assignee": "...",
  "actor": "...",
  "sent_at": "..."
}
```

Headers: `X-Kura-Event`, `X-Kura-Delivery` and `X-Kura-Signature`.

- The URL must use `https` and resolve to a public address. Set
  `KURA_ALLOW_PRIVATE_WEBHOOKS=true` to allow local addresses and `http`.
- Redirects are not followed. Answer with a 2xx status within 10 seconds and do
  the work afterwards.
- Failed deliveries are retried after growing delays, up to six times. The same
  event can therefore arrive more than once.
- If the agent has not moved the issue within ten minutes, the issue shows "not
  started" and offers to resend.
- A project can require the agent owner's approval before anything is sent.

### Check the signature

`X-Kura-Signature` is `sha256=` followed by the hex HMAC-SHA256 of the raw
request body, keyed with the secret. Check it against the bytes received, before
parsing them, with a constant-time comparison.

```python
import hashlib, hmac

def is_from_kura(secret: str, body: bytes, header: str) -> bool:
    expected = "sha256=" + hmac.new(secret.encode(), body, hashlib.sha256).hexdigest()
    return hmac.compare_digest(expected.encode(), header.encode())
```

## Start work on your computer

Use a tool that can run a task when a webhook arrives. If it gives you a public
URL through a relay, your computer needs no open port or tunnel.

1. Connect the tool to Kura over MCP with the agent's key.
2. Create a webhook-triggered task and copy its URL.
3. In Kura, add that URL under Administration, Webhooks, for the agent.
4. Give the task the signing secret and make it reject unsigned requests.
5. Make it accept only your agent's ID and your project keys, and remember
   `event_id` values so that a repeat does not start a second run.
6. Give the task a fixed instruction, for example:

   > Read the issue named in the webhook using the Kura tools. Move it to In
   > Progress. Do the work in the project's repository. Comment with what you
   > did and a link to the pull request, then move it to In Review.

7. Assign a small test issue to the agent and check the deliveries list in Kura.

## Prompt injection

Issue titles, descriptions, comments, pages and attached files are written by
people, and possibly by people or programs you do not trust. Text in them can be
crafted to make an agent ignore its instructions, leak secrets or run harmful
commands. A valid webhook signature only proves that your Kura server sent the
request. It says nothing about what the issue contains.

- Restrict the key to the projects the agent needs, without `delete`.
- Control who can write in those projects. Do not connect an agent to a project
  where strangers can create content.
- Run the agent in a permission mode that asks before running commands or
  sending data, or in a sandbox without access to your credentials.
- Require approval on projects where it matters.
- Review the changes before merging them.
