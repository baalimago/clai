---
name: clai-ask-session
description: How to ask a past clai conversation a question by forking it. The fork carries the whole chat, the profile and the model, so the session answers from its own history, and the original chat stays as it was. Load it before asking a previous session anything.
---

# Asking a past session with clai chat fork

A fork is a copy of a chat that takes one new prompt. The copy carries the whole conversation, the profile and the model of the chat it copies. The original chat is not written to, so you can fork it as often as you need, in parallel.

## 1. Read the help first

Flags change between versions. Before your first fork, start `clai chat fork -h` with `async_cmd`, await it and read its log:

`async_cmd(command: "clai", args: ["chat", "fork", "-h"])`

Trust that output over this page.

## 2. When to fork, and when to read

Your lookback tools (`search_conversations`, `inspect_conversation`, `read_message`) are cheaper and exact when you can name what you want: a keyword, a file name, a date, a command. Fork when you cannot.

| The question | Use |
| --- | --- |
| What did we say about `<keyword>`? | lookback read |
| Where is `X` set? | lookback read |
| Why did we pick this design? | fork |
| What did you change, and does it still hold? | fork |
| What is still open from that session? | fork |

A fork answers as the session itself: its profile, prompt, model and tools are the ones it had. That is what you want when the session is the agent that did the work. The whole transcript goes in as input, so a fork costs more than a read; on a vendor that caches prompt prefixes the parent's part reads from the cache when the flags repeat (see 4).

## 3. Find the chat

The chat is named by an id or by a row index; both work.

- With lookback: `search_conversations` returns `id=<chat_id>` on each row. `inspect_conversation` and `read_message` take the same id.
- Without lookback: start `clai chat list -n` with `async_cmd` and read the `Index` column. Rows count from 0, newest first, and hold clai's own chats, the sessions of other coding agents and grouped chats. The `-re continues:` line above the table names the chat of the previous query.
- `cc:<chatID>` names the copy of a chat synced on clai.chat.

A session from Claude Code, Codex or another agent is a row in the same list. `chat fork` clones it into a native chat first and answers from that copy; the clone stays.

## 4. Fork it

The command is always `clai`, started with `async_cmd`. The query flags go after `fork` and before the chat; the question is the last item, as one string:

`["chat", "fork", "-ro", "-summarize=false", "-t", "<tool,tool,...>", "<id-or-index>", "<question>"]`

The flags do these things:

- `-ro` (reply only) keeps the copy's tool calls, tool output and reasoning on stderr, so stdout is the answer alone.
- `-summarize=false` skips a summary. The copy carries the parent's title and summary already.
- `-t` sets the tools the copy may call. A copy of a chat whose profile carries write tools gets them back unless `-t` narrows them: pass read tools such as `git,rg,cat,rows_between,ls,find`, unless the question needs more. Omit `-t` when the copy needs no tools and the profile leaves tools off.
- `-cm` picks the model. Without it the run uses the chat's own model. Keep the model and the tool flags the same on every fork of one chat: a fork repeats the parent's request prefix, and a vendor that caches prompt prefixes charges the cached rate for it only when the prefix matches.
- `-lb` adds the lookback tools, and `-p` or `-prp` replaces the chat's profile for this run. The chat's stamped profile and model come back; the flags it was run with do not: repeat what the question needs.

The prompt is required. Ask one question per fork and put all of it in that one argument.

## 5. Run it and read the answer

1. Start the fork with `async_cmd`. It returns an id straight away. Start several forks at once, up to 8, of one chat or of many: each fork is its own chat file, so they do not race.
2. Call `async_cmd_await` once with all their ids and a `timeout_seconds` that fits the question (300 to 900).
3. Read the answer with `async_cmd_logs`: the stdout preview is the answer. A preview marked truncated has the full text in `log_path`; read it with `cat`. A failed fork's stderr says why.
4. The new chat's id is on stderr as `fork <new-id> of <parent-id>`. For a follow-up that depends on the first answer, continue that id: `["-ro", "-summarize=false", "chat", "continue", "<new-id>", "<follow-up>"]`. For an independent question, fork the parent again; its prefix is cached and the first answer stays as it was.

## 6. Check the answer

- Treat the answer as a claim. Before you keep it, check one concrete point yourself against the files or the transcript.
- `could not find chat "<id>"` means the id or index is stale: list or search again.
- A fork is a new chat. It stays in `clai chat list` and becomes the machine's previous query. Do not reach a chat with `-re`; name it by its id.

## Rules

- Use `async_cmd` only to run `clai`, unless your own instructions name another program.
- Never claim the session said something without having read its stdout.
- Use `chat fork`. Never send your own question to the original with `chat continue`: a continue writes into the chat it names, and that chat may be the user's own session.