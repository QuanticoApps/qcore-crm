# Connect an AI agent

The CRM speaks the [Model Context Protocol](https://modelcontextprotocol.io) over HTTP. An agent needs two things: the address and a key.

## 1. Make a key

On the screens: **Account**, then **Keys and AI assistants**, then **+ New key**. Or on the computer that runs the CRM:

```sh
./keygen.sh you@example.com "my agent"
```

It prints the key once, and the end of the address.

A key gives full access to your data, including deleting rows. Remove it under **Account** to cut an agent off.

## 2a. Local CRM, local agent

The address is `http://localhost:8080/v1/t/<organisation>/mcp`.

Claude Code:

```sh
claude mcp add --transport http crm "http://localhost:8080/v1/t/<organisation>/mcp" \
  --header "Authorization: Bearer <key>"
```

Then ask it, for example, "list my tabs".

## 2b. Hosted CRM

The same, with your own `https://` address:

```sh
claude mcp add --transport http crm "https://crm.example.com/v1/t/<organisation>/mcp" \
  --header "Authorization: Bearer <key>"
```

## Other agents

Any agent that connects to an MCP server over HTTP and lets you set a header works the same way: give it the address and `Authorization: Bearer <key>`. Only Claude Code and the official Python library have been tried.

Web assistants often require a different sign-in (OAuth), which this CRM does not have.

## What an agent can do

List, search, add, change and delete rows; read emails; add tabs, fields and rules; work the skipped list. Deleting tabs, fields or rules is done on the screens or the API.

Whatever an agent reads, including email text, goes to the company that runs it.
