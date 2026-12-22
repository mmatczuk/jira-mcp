# Jira MCP

Give your AI agent full Jira access with just 4 tools.

Most Jira MCPs dump their entire API surface into the model's context. The agent wastes tokens picking between `jira_get_issue`, `jira_fetch_issue`, `jira_issue_get`... and still gets it wrong.

jira-mcp gives the model exactly what it needs:

| Tool | What it does |
|---|---|
| `jira_read` | Fetch issues by key, search by JQL, list projects/boards/sprints, get remote links |
| `jira_write` | Create, update, delete, transition, comment, link, remote link, set parent — Markdown by default, supports `dry_run` |
| `jira_schema` | Discover fields, transitions, link types, and allowed values |
| `jira_user_search` | Find users by name or email, get account IDs for assignment |

Four tools that compose naturally: schema to discover, read to find, write to change, user search to resolve people. Less surface area means fewer wrong picks, fewer redundant calls, more context for your actual work.

**Your credentials stay on your machine.** jira-mcp runs as a local process over stdio — no server, no proxy, nothing between your agent and Atlassian.

**Smart by default.** jira-mcp hides Jira's complexity so your agent doesn't have to learn it:

- **User search** — `jira_user_search` resolves names and emails to account IDs in one call. No more guessing JQL syntax for assignee lookups.
- **Required field validation** — before creating an issue, jira-mcp checks the project's required fields and returns missing ones by name with allowed values. Your agent gets it right on the first try instead of decoding opaque `customfield_10104` errors.
- **Issue type validation** — if the issue type doesn't exist in the target project, the error lists available types immediately.
- **Issue linking by name** — `jira_write` accepts `links: [{type: "Blocks", from, to}]` and resolves type names to the right link. Discover available types via `jira_schema resource=link_types`. No raw link IDs, no inward/outward confusion. `parent_key` sets an Epic (or other parent) in the same call.
- **Confluence page links** — `jira_write action=remote_link` detects a Confluence `/wiki/` page URL and writes the link as a Confluence page, so it lands in the issue's Confluence content panel with the page's live title instead of the Web links panel as a plain URL. Jira needs an undocumented `globalId` shape and application type for that; jira-mcp derives both. Pass `remote_link.confluence_page_id` for a short link, or an explicit `global_id` to opt out.
- **Wiki-markup safety** — descriptions and comments expect Markdown and are converted to ADF on the v3 API. Wiki-markup tokens (`{code}`, `{{inline}}`, `h1.`, `[text|url]`) are detected and rejected so a `jira_read → jira_write` round-trip cannot silently render as literal tokens.

## Markdown support that just works

Your agent already speaks Markdown. So does jira-mcp.

Write descriptions and comments in plain Markdown — headings, lists, code blocks, tables, links — and they show up as native Jira content. No ADF schemas to learn, no wiki-markup quirks, no escape sequences. Tables render as tables. Line breaks stay where you put them.

Need legacy wiki-markup for a specific case? Set `description_format: "wiki"` and the raw string goes through untouched.

## Compared to [mcp-atlassian](https://github.com/sooperset/mcp-atlassian)

mcp-atlassian is a full Atlassian suite — 72 tools, Confluence, OAuth, SSE transport. That's powerful, and it's the right pick if you need all of it.

jira-mcp does one thing: Jira. And it does it with as little friction as possible.

**Why that matters for your agent:**
- **4 tools, not 72** — less context burned, sharper focus, fewer hallucinated tool calls
- **Zero runtime dependencies** — single Go binary, no Python, no venv, no pip
- **Works out of the box** — API token auth, stdio transport, ship it

Use mcp-atlassian if you need Confluence, OAuth, or SSE. Use jira-mcp if you want Jira to just work.

## Compared to [acli](https://developer.atlassian.com/cloud/acli/guides/introduction/)

acli is great for humans typing commands in a terminal. jira-mcp is built for AI agents — and that difference matters.

When you give an AI shell access, it can do anything: delete users, change org settings, trigger [Rovodev](https://www.atlassian.com/software/rovo/dev). jira-mcp limits the blast radius to Jira. Structured tool calls instead of shell execution means no injection risk, no accidental admin actions, and a model that stays in its lane.

**jira-mcp gives your AI agent:**
- **Safety by default** — no shell injection risk, Jira-only blast radius
- **Native Markdown** — write comments and descriptions in Markdown, it converts automatically
- **Built-in dry run** — preview every write before it happens
- **Lean context** — 4 tools vs. the full CLI surface; your agent stays focused
- **One-line read-only mode** — just instruct the model to use `jira_read` only, no extra tokens needed

Use acli when a human is at the keyboard or when you need Admin/Rovodev operations. Use jira-mcp when an AI agent is driving.

## Quick start

**Prerequisites:** A JIRA Cloud account with an API token.

### 1. Get an API token

1. Go to [API token management](https://id.atlassian.com/manage-profile/security/api-tokens)
2. Click "Create API token"
3. Give it a label, click "Create"
4. Copy the token immediately — you can't see it again

### 2. Install and add to Claude Code

Pick one path:

**Homebrew**

```bash
brew tap mmatczuk/jira-mcp https://github.com/mmatczuk/jira-mcp
brew install jira-mcp
```

```bash
claude mcp add-json jira '{
  "command": "jira-mcp",
  "env": {
    "JIRA_URL": "https://yourcompany.atlassian.net",
    "JIRA_EMAIL": "you@company.com",
    "JIRA_API_TOKEN": "your-api-token"
  }
}'
```

**Docker**

No install needed. The `-e VAR` flags (without a value) forward each variable from `env` into the container:

```bash
claude mcp add-json jira '{
  "command": "docker",
  "args": [
    "run", "-i", "--rm",
    "-e", "JIRA_URL",
    "-e", "JIRA_EMAIL",
    "-e", "JIRA_API_TOKEN",
    "mmatczuk/jira-mcp"
  ],
  "env": {
    "JIRA_URL": "https://yourcompany.atlassian.net",
    "JIRA_EMAIL": "you@company.com",
    "JIRA_API_TOKEN": "your-api-token"
  }
}'
```

**Binary**

Download the binary for your platform from the [releases page](https://github.com/mmatczuk/jira-mcp/releases) and put it on your `PATH`, then:

```bash
claude mcp add-json jira '{
  "command": "jira-mcp",
  "env": {
    "JIRA_URL": "https://yourcompany.atlassian.net",
    "JIRA_EMAIL": "you@company.com",
    "JIRA_API_TOKEN": "your-api-token"
  }
}'
```

### 3. Verify it works

First, confirm Claude Code picked up the server:

```bash
claude mcp list
```

You should see:

```
Checking MCP server health...

jira: jira-mcp - ✓ Connected
```

Then open a Claude Code session and ask: *"List my Jira projects"*:

```
❯ List my Jira projects

⏺ jira - jira_read (MCP)(resource: "projects")
  ⎿  Found 3 project(s)

⏺ 3 projects:

  - ACME — Acme Corp
  - PLAT — Platform
  - OPS — Operations
```

If you see your projects, you're set. If not, check the server logs for errors and verify your credentials.

### Other MCP clients

Use the same binary and env vars. The server speaks standard MCP over stdio.

## Scoped API token

A scoped API token limits what the token can do and expires in 1 to 365 days. It is optional. The Quick start token keeps working with no change.

### 1. Create the token

1. Go to [API token management](https://id.atlassian.com/manage-profile/security/api-tokens)
2. Click "Create API token with scopes" and select the Jira app
3. Select these scopes:

| Scope | Used for |
|---|---|
| `read:jira-work` | issues, search, projects, fields, transitions, links, attachments |
| `read:jira-user` | current user, user search |
| `read:board-scope:jira-software` | boards |
| `read:project:jira` | boards |
| `read:sprint:jira-software` | sprints, sprint issues |
| `read:issue-details:jira` | sprint issues |
| `read:jql:jira` | sprint issues |
| `write:jira-work` | create, update, delete, transition, comments, links, attachments |
| `write:sprint:jira-software` | move issues to a sprint |

Leave out the two `write:` scopes for a read-only token.

`jira_schema` field options call a Jira administration endpoint. The request fails for a user who is not a Jira administrator, with either token type. For an administrator, a scoped token also needs a scope for Jira administration. `manage:jira-configuration` is the classic scope for that, it also allows changes to the Jira configuration, and it was not tested. Every other tool works with the scopes above.

### 2. Configure the server

Set `JIRA_TOKEN_TYPE` to `scoped`, and give the server the token from one of the [token sources](#token-sources).

The server reads the cloud ID of your site from `JIRA_URL` and sends its requests to `https://api.atlassian.com/ex/jira/{cloudId}`. The `self` URLs in responses then point at that address.

## Token sources

The token does not have to be in the configuration. The server uses the first source that is set:

1. `JIRA_API_TOKEN`: the token value.
2. `JIRA_API_TOKEN_CMD`: a shell command that prints the token. The server runs it with `sh -c`.
3. The macOS Keychain item with service `jira-mcp` and your `JIRA_EMAIL` as the account. The server reads it when neither variable is set.

The three sources work with both token types.

**A password manager**, for example the 1Password CLI:

```json
"env": {
  "JIRA_URL": "https://yourcompany.atlassian.net",
  "JIRA_EMAIL": "you@company.com",
  "JIRA_TOKEN_TYPE": "scoped",
  "JIRA_API_TOKEN_CMD": "op read 'op://<vault>/<item>/credential'"
}
```

**The macOS Keychain.** Copy the token to the clipboard, then store it once. The token is not in your shell history:

```bash
security add-generic-password -U -s jira-mcp -a you@company.com -w "$(pbpaste)"
```

Do not use `-w` with no value. The prompt that follows keeps only the first 128 characters, and an API token is longer.

With `JIRA_API_TOKEN_CMD` or the Keychain:

- The server reads the token at the first Jira request, not at startup. A password manager that asks for approval asks once for each server process, and only in a session that uses Jira.
- The server keeps the token in memory. If Jira answers 401, the server reads the token again at the next request.
- The server makes no Jira request at startup. It takes the current user and the project list for its instructions from `jira-mcp/startup.json` in your user cache directory, and writes that file after the first successful request. The file holds names, keys and your account ID. The first start on a machine has neither in the instructions.

`JIRA_API_TOKEN_CMD` does not work in the Docker image, which has no shell. Use `JIRA_API_TOKEN` there.

**The token value in the configuration.** Use this source only if the other two do not fit. The token is then in plain text in the configuration file of your MCP client:

```bash
claude mcp add-json jira '{
  "command": "jira-mcp",
  "env": {
    "JIRA_URL": "https://yourcompany.atlassian.net",
    "JIRA_EMAIL": "you@company.com",
    "JIRA_TOKEN_TYPE": "scoped",
    "JIRA_API_TOKEN": "your-scoped-token"
  }
}'
```

## License

MIT
